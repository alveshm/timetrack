package spreadsheet

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Este arquivo lê e regrava o .xlsx direto no XML. Só as partes que mudam são
// escritas de novo; o resto do arquivo (estilos, imagens, comentários, senhas
// das abas) sai com os mesmos bytes do modelo.

const (
	// maxUnpacked limita o modelo descompactado, contra zip bomb.
	maxUnpacked = 32 << 20
	maxParts    = 2000
)

type workbook struct {
	files   []*zip.File
	parts   map[string][]byte // partes lidas; as de changed são regravadas
	changed map[string]bool
	removed map[string]bool
	sheets  []*sheet
	strings []string
	// newStrings são os textos que entram no fim de sharedStrings.xml.
	stringsPart string
	stringIndex map[string]int
	newStrings  []string
}

type sheet struct {
	name string
	part string
	// head vai até a tag <sheetData>, inclusive; tail começa em </sheetData>.
	head, tail string
	rows       []*row
	changed    bool
}

type row struct {
	num   int
	attrs []xml.Attr // sem r
	cells []*cell    // em ordem de coluna
}

type cell struct {
	col   int        // A = 1
	attrs []xml.Attr // sem r e t
	typ   string     // atributo t
	f     *formula
	v     string
	hasV  bool
	// inline é o texto de <is>, usado só com typ inlineStr.
	inline string
}

type formula struct {
	attrs []xml.Attr
	text  string
}

func (f *formula) attr(name string) string {
	for _, a := range f.attrs {
		if a.Name.Space == "" && a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (f *formula) setAttr(name, value string) {
	for i, a := range f.attrs {
		if a.Name.Space == "" && a.Name.Local == name {
			f.attrs[i].Value = value
			return
		}
	}
	f.attrs = append(f.attrs, xml.Attr{Name: xml.Name{Local: name}, Value: value})
}

func (f *formula) isArray() bool { return f.attr("t") == "array" }

func openWorkbook(data []byte) (*workbook, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, templateErrorf("o arquivo não é uma planilha .xlsx")
	}
	if len(zr.File) > maxParts {
		return nil, templateErrorf("a planilha tem arquivos internos demais")
	}
	w := &workbook{
		files: zr.File, parts: map[string][]byte{},
		changed: map[string]bool{}, removed: map[string]bool{}, stringIndex: map[string]int{},
	}
	left := int64(maxUnpacked)
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, ".xml") && !strings.HasSuffix(f.Name, ".rels") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, templateErrorf("a planilha está corrompida (%s)", f.Name)
		}
		b, err := io.ReadAll(io.LimitReader(rc, left+1))
		rc.Close()
		if err != nil {
			return nil, templateErrorf("a planilha está corrompida (%s)", f.Name)
		}
		if left -= int64(len(b)); left < 0 {
			return nil, templateErrorf("a planilha é grande demais")
		}
		w.parts[f.Name] = b
	}
	if err := w.readSheets(); err != nil {
		return nil, err
	}
	return w, nil
}

const workbookPart = "xl/workbook.xml"

func (w *workbook) readSheets() error {
	var book struct {
		Sheets []struct {
			Name string     `xml:"name,attr"`
			Attr []xml.Attr `xml:",any,attr"`
		} `xml:"sheets>sheet"`
	}
	var rels struct {
		Rel []struct {
			ID     string `xml:"Id,attr"`
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	raw, ok := w.parts[workbookPart]
	if !ok {
		return templateErrorf("o arquivo não é uma planilha .xlsx")
	}
	if err := xml.Unmarshal(raw, &book); err != nil {
		return templateErrorf("a planilha está corrompida (%s)", workbookPart)
	}
	if err := xml.Unmarshal(w.parts["xl/_rels/workbook.xml.rels"], &rels); err != nil {
		return templateErrorf("a planilha está corrompida (workbook.xml.rels)")
	}
	target := map[string]string{}
	for _, r := range rels.Rel {
		p := path.Join("xl", r.Target)
		if strings.HasPrefix(r.Target, "/") {
			p = strings.TrimPrefix(r.Target, "/")
		}
		target[r.ID] = p
		if strings.HasSuffix(r.Type, "/sharedStrings") {
			w.stringsPart = p
		}
	}
	if w.stringsPart != "" {
		if err := w.readStrings(); err != nil {
			return err
		}
	}
	for _, s := range book.Sheets {
		id := ""
		for _, a := range s.Attr {
			if a.Name.Local == "id" {
				id = a.Value
			}
		}
		part := target[id]
		raw, ok := w.parts[part]
		if !ok {
			continue // aba de gráfico ou parte ausente
		}
		sh, err := parseSheet(string(raw))
		if errors.Is(err, errNoSheetData) {
			continue
		}
		if err != nil {
			return templateErrorf("não consegui ler a aba %q: %v", s.Name, err)
		}
		sh.name, sh.part = s.Name, part
		w.sheets = append(w.sheets, sh)
	}
	return nil
}

func (w *workbook) readStrings() error {
	var sst struct {
		SI []struct {
			T string `xml:"t"`
			R []struct {
				T string `xml:"t"`
			} `xml:"r"`
		} `xml:"si"`
	}
	if err := xml.Unmarshal(w.parts[w.stringsPart], &sst); err != nil {
		return templateErrorf("a planilha está corrompida (textos)")
	}
	for i, si := range sst.SI {
		s := si.T
		for _, r := range si.R {
			s += r.T
		}
		w.strings = append(w.strings, s)
		// Texto com formatação no meio não serve para as células preenchidas.
		if _, dup := w.stringIndex[s]; !dup && len(si.R) == 0 {
			w.stringIndex[s] = i
		}
	}
	return nil
}

func (w *workbook) sheet(name string) *sheet {
	for _, s := range w.sheets {
		if strings.EqualFold(s.name, name) {
			return s
		}
	}
	return nil
}

var errNoSheetData = errors.New("aba sem células")

func parseSheet(src string) (*sheet, error) {
	dec := xml.NewDecoder(strings.NewReader(src))
	sh := &sheet{}
	var (
		r       *row
		c       *cell
		text    strings.Builder
		inData  bool
		nextRow = 1
	)
	for {
		start := dec.InputOffset()
		tok, err := dec.RawToken()
		if err == io.EOF {
			return nil, errNoSheetData
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if t.Name.Local == "sheetData" {
				if t.Name.Space != "" {
					return nil, errors.New("formato de XML não suportado; salve de novo pelo Excel")
				}
				inData = true
				sh.head = src[:dec.InputOffset()]
				continue
			}
			if !inData {
				continue
			}
			switch t.Name.Local {
			case "row":
				r = &row{num: nextRow}
				for _, a := range t.Attr {
					if a.Name.Space == "" && a.Name.Local == "r" {
						if r.num, err = strconv.Atoi(a.Value); err != nil {
							return nil, err
						}
						continue
					}
					r.attrs = append(r.attrs, a)
				}
				if r.num < nextRow {
					return nil, errors.New("linhas fora de ordem")
				}
				nextRow = r.num + 1
				sh.rows = append(sh.rows, r)
			case "c":
				if r == nil {
					return nil, errors.New("célula fora de linha")
				}
				c = &cell{col: 1}
				if n := len(r.cells); n > 0 {
					c.col = r.cells[n-1].col + 1
				}
				for _, a := range t.Attr {
					switch {
					case a.Name.Space == "" && a.Name.Local == "r":
						ref, ok := parseCellRef(a.Value)
						if !ok {
							return nil, fmt.Errorf("célula %q inválida", a.Value)
						}
						if ref.col < c.col {
							return nil, errors.New("células fora de ordem")
						}
						c.col = ref.col
					case a.Name.Space == "" && a.Name.Local == "t":
						c.typ = a.Value
					default:
						c.attrs = append(c.attrs, a)
					}
				}
				r.cells = append(r.cells, c)
			case "f":
				if c == nil {
					return nil, errors.New("fórmula fora de célula")
				}
				c.f = &formula{attrs: slices.Clone(t.Attr)}
				text.Reset()
			case "v", "t":
				text.Reset()
			}
		case xml.CharData:
			if inData {
				text.Write(t)
			}
		case xml.EndElement:
			if !inData {
				continue
			}
			switch t.Name.Local {
			case "sheetData":
				sh.tail = src[start:]
				expandSharedFormulas(sh)
				return sh, nil
			case "row":
				r = nil
			case "c":
				c = nil
			case "f":
				if c != nil && c.f != nil {
					c.f.text = text.String()
				}
			case "v":
				if c != nil {
					c.v, c.hasV = text.String(), true
				}
			case "t":
				if c != nil {
					c.inline += text.String()
				}
			}
		}
	}
}

// expandSharedFormulas troca as fórmulas compartilhadas (gravadas uma vez para
// um bloco de células) por fórmulas comuns, para cada linha andar sozinha.
func expandSharedFormulas(sh *sheet) {
	type master struct {
		text string
		row  int
		col  int
	}
	shared := map[string]master{}
	for _, r := range sh.rows {
		for _, c := range r.cells {
			if c.f == nil || c.f.attr("t") != "shared" {
				continue
			}
			si := c.f.attr("si")
			if c.f.text != "" {
				shared[si] = master{c.f.text, r.num, c.col}
			} else if m, ok := shared[si]; ok {
				c.f.text = translate(m.text, r.num-m.row, c.col-m.col)
			}
			c.f.attrs = nil
		}
	}
}

func (s *sheet) row(num int) *row {
	i, ok := slices.BinarySearchFunc(s.rows, num, func(r *row, n int) int { return r.num - n })
	if !ok {
		return nil
	}
	return s.rows[i]
}

func (r *row) cell(col int) *cell {
	if r == nil {
		return nil
	}
	i, ok := slices.BinarySearchFunc(r.cells, col, func(c *cell, n int) int { return c.col - n })
	if !ok {
		return nil
	}
	return r.cells[i]
}

// ensure devolve a célula da linha, criando uma vazia se preciso.
func (r *row) ensure(col int) *cell {
	i, ok := slices.BinarySearchFunc(r.cells, col, func(c *cell, n int) int { return c.col - n })
	if !ok {
		r.cells = slices.Insert(r.cells, i, &cell{col: col})
	}
	return r.cells[i]
}

func (c *cell) setNumber(n float64) {
	c.typ, c.v, c.hasV, c.inline = "", strconv.FormatFloat(n, 'g', -1, 64), true, ""
}

func (c *cell) clear() { c.typ, c.v, c.hasV, c.inline, c.f = "", "", false, "", nil }

// setText grava um texto na tabela de textos do arquivo, como o Excel faz.
func (w *workbook) setText(c *cell, s string) {
	c.f, c.inline = nil, ""
	if w.stringsPart == "" { // modelo sem nenhum texto: não acontece na prática
		c.typ, c.v, c.hasV = "str", s, true
		return
	}
	i, ok := w.stringIndex[s]
	if !ok {
		i = len(w.strings)
		w.strings = append(w.strings, s)
		w.newStrings = append(w.newStrings, s)
		w.stringIndex[s] = i
	}
	c.typ, c.v, c.hasV = "s", strconv.Itoa(i), true
}

var (
	reSSTTag   = regexp.MustCompile(`<sst\b[^>]*>`)
	reSSTCount = regexp.MustCompile(` (?:unique)?[cC]ount="\d+"`)
	reCalcPr   = regexp.MustCompile(`<calcPr\b[^>]*?(/?)>`)
	reFullCalc = regexp.MustCompile(` fullCalcOnLoad="[^"]*"`)
	reChainRel = regexp.MustCompile(`<Relationship\b[^>]*/calcChain"[^>]*/>`)
	reChainCT  = regexp.MustCompile(`<Override\b[^>]*PartName="/xl/calcChain\.xml"[^>]*/>`)
)

// bytes monta o .xlsx com as mudanças.
func (w *workbook) bytes() ([]byte, error) {
	for _, s := range w.sheets {
		if s.changed {
			w.setPart(s.part, []byte(s.xml()))
		}
	}
	if len(w.newStrings) > 0 {
		src := string(w.parts[w.stringsPart])
		// As contagens são opcionais; sem elas o Excel conta sozinho.
		src = reSSTTag.ReplaceAllStringFunc(src, func(tag string) string { return reSSTCount.ReplaceAllString(tag, "") })
		var b strings.Builder
		for _, s := range w.newStrings {
			b.WriteString(`<si><t xml:space="preserve">` + escapeText(s) + `</t></si>`)
		}
		i := strings.LastIndex(src, "</sst>")
		if i < 0 {
			return nil, templateErrorf("a planilha está corrompida (textos)")
		}
		w.setPart(w.stringsPart, []byte(src[:i]+b.String()+src[i:]))
		w.newStrings = nil
	}
	// O Excel refaz todas as contas ao abrir e recria a ordem de cálculo. Os
	// valores gravados servem para quem só mostra o arquivo (prévia do e-mail,
	// Quick Look).
	book := string(w.parts[workbookPart])
	if reCalcPr.MatchString(book) {
		book = reCalcPr.ReplaceAllStringFunc(book, func(tag string) string {
			tag = reFullCalc.ReplaceAllString(tag, "")
			return "<calcPr fullCalcOnLoad=\"1\"" + strings.TrimPrefix(tag, "<calcPr")
		})
		w.setPart(workbookPart, []byte(book))
	}
	if _, ok := w.parts["xl/calcChain.xml"]; ok {
		w.removed["xl/calcChain.xml"] = true
		const rels, types = "xl/_rels/workbook.xml.rels", "[Content_Types].xml"
		w.setPart(rels, reChainRel.ReplaceAll(w.parts[rels], nil))
		w.setPart(types, reChainCT.ReplaceAll(w.parts[types], nil))
	}

	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, f := range w.files {
		if w.removed[f.Name] {
			continue
		}
		if !w.changed[f.Name] {
			if err := zw.Copy(f); err != nil {
				return nil, err
			}
			continue
		}
		dst, err := zw.CreateHeader(&zip.FileHeader{Name: f.Name, Method: zip.Deflate, Modified: f.Modified})
		if err != nil {
			return nil, err
		}
		if _, err := dst.Write(w.parts[f.Name]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func (w *workbook) setPart(name string, data []byte) {
	w.parts[name] = data
	w.changed[name] = true
}

func (s *sheet) xml() string {
	var b strings.Builder
	b.WriteString(s.head)
	for _, r := range s.rows {
		fmt.Fprintf(&b, `<row r="%d"`, r.num)
		writeAttrs(&b, r.attrs)
		if len(r.cells) == 0 {
			b.WriteString("/>")
			continue
		}
		b.WriteString(">")
		for _, c := range r.cells {
			fmt.Fprintf(&b, `<c r="%s%d"`, colName(c.col), r.num)
			writeAttrs(&b, c.attrs)
			if c.typ != "" {
				b.WriteString(` t="` + escapeAttr(c.typ) + `"`)
			}
			if c.f == nil && !c.hasV && c.inline == "" {
				b.WriteString("/>")
				continue
			}
			b.WriteString(">")
			if c.f != nil {
				b.WriteString("<f")
				writeAttrs(&b, c.f.attrs)
				b.WriteString(">" + escapeText(c.f.text) + "</f>")
			}
			if c.inline != "" {
				b.WriteString(`<is><t xml:space="preserve">` + escapeText(c.inline) + "</t></is>")
			}
			if c.hasV {
				if strings.TrimSpace(c.v) != c.v {
					b.WriteString(`<v xml:space="preserve">`)
				} else {
					b.WriteString("<v>")
				}
				b.WriteString(escapeText(c.v) + "</v>")
			}
			b.WriteString("</c>")
		}
		b.WriteString("</row>")
	}
	b.WriteString(s.tail)
	return b.String()
}

func writeAttrs(b *strings.Builder, attrs []xml.Attr) {
	for _, a := range attrs {
		b.WriteByte(' ')
		if a.Name.Space != "" {
			b.WriteString(a.Name.Space + ":")
		}
		b.WriteString(a.Name.Local + `="` + escapeAttr(a.Value) + `"`)
	}
}

var (
	textEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r", "&#13;")
	attrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "\n", "&#10;", "\r", "&#13;", "\t", "&#9;")
	unescaper   = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&apos;", "'", "&amp;", "&")
)

// escapeText escapa um texto para XML e tira os caracteres que o XML proíbe.
func escapeText(s string) string {
	return textEscaper.Replace(strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' || r == 0xFFFE || r == 0xFFFF {
			return -1
		}
		return r
	}, s))
}

func escapeAttr(s string) string { return attrEscaper.Replace(s) }
