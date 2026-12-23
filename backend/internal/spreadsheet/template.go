// Package spreadsheet preenche a planilha de horas da pessoa.
//
// O modelo é o próprio arquivo .xlsx que a empresa usa: uma aba por mês
// (AGOSTO, SETEMBRO...), com uma linha por dia, e um painel que soma tudo. O
// pacote não recria a planilha: ele escreve os horários nas células de
// preencher e deixa fórmulas, formatação, listas e proteção como estão no
// modelo. Ver docs/planilha.md.
package spreadsheet

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// TemplateError é um problema do modelo, com mensagem para a pessoa.
type TemplateError struct{ msg string }

func (e *TemplateError) Error() string { return e.msg }

func templateErrorf(format string, args ...any) error {
	return &TemplateError{msg: fmt.Sprintf(format, args...)}
}

// Month é um mês do calendário.
type Month struct {
	Year  int
	Month time.Month
}

func (m Month) String() string { return fmt.Sprintf("%04d-%02d", m.Year, int(m.Month)) }

// First é a meia-noite do primeiro dia no fuso.
func (m Month) First(loc *time.Location) time.Time {
	return time.Date(m.Year, m.Month, 1, 0, 0, 0, 0, loc)
}

// Next é o mês seguinte.
func (m Month) Next() Month { return MonthOf(m.First(time.UTC).AddDate(0, 1, 0)) }

// MonthOf é o mês de t.
func MonthOf(t time.Time) Month { return Month{t.Year(), t.Month()} }

// ParseMonth lê "2026-12".
func ParseMonth(s string) (Month, bool) {
	t, err := time.Parse("2006-01", s)
	return MonthOf(t), err == nil
}

// MonthInfo descreve uma aba de mês do modelo.
type MonthInfo struct {
	Month Month
	Sheet string
	// Minutes são as horas que já estão no arquivo.
	Minutes int
}

// Project é um nome da lista de projetos do modelo.
type Project struct {
	Name string
	// InPanel diz se o painel soma este projeto. O modelo pode ter projetos na
	// lista suspensa que ficaram fora do painel.
	InPanel bool
}

// Template é um modelo aberto.
type Template struct {
	w      *workbook
	months []*monthSheet
}

// monthSheet é uma aba de mês reconhecida pelo cabeçalho da tabela.
type monthSheet struct {
	*sheet
	month Month
	cols  columns
	// first e last são a primeira e a última linha com data.
	first, last int
}

// columns guarda a coluna de cada campo (A = 1).
type columns struct {
	status, date                        int
	morningIn, morningOut, morningTotal int
	noonIn, noonOut, noonTotal          int
	exitDate, total                     int
	project, note                       int
}

var monthNames = map[string]time.Month{
	"JANEIRO": 1, "FEVEREIRO": 2, "MARCO": 3, "ABRIL": 4, "MAIO": 5, "JUNHO": 6, "JULHO": 7,
	"AGOSTO": 8, "SETEMBRO": 9, "OUTUBRO": 10, "NOVEMBRO": 11, "DEZEMBRO": 12,
}

var accents = strings.NewReplacer(
	"Á", "A", "À", "A", "Â", "A", "Ã", "A", "É", "E", "Ê", "E", "Í", "I",
	"Ó", "O", "Ô", "O", "Õ", "O", "Ú", "U", "Ü", "U", "Ç", "C")

// Normalize compara nomes sem ligar para maiúsculas, acentos e espaços.
func Normalize(s string) string {
	return accents.Replace(strings.ToUpper(strings.Join(strings.Fields(s), " ")))
}

// Open lê e confere um modelo. Erros do próprio arquivo são *TemplateError.
func Open(data []byte) (*Template, error) {
	w, err := openWorkbook(data)
	if err != nil {
		return nil, err
	}
	t := &Template{w: w}
	seen := map[Month]string{}
	for _, sh := range w.sheets {
		name, _, _ := strings.Cut(Normalize(sh.name), " ")
		month, ok := monthNames[name]
		if !ok {
			continue
		}
		ms := t.readMonth(sh, month)
		if ms == nil {
			continue
		}
		if other, dup := seen[ms.month]; dup {
			return nil, templateErrorf("as abas %q e %q são do mesmo mês (%s)", other, sh.name, ms.month)
		}
		seen[ms.month] = sh.name
		t.months = append(t.months, ms)
	}
	if len(t.months) == 0 {
		return nil, templateErrorf("não achei nenhuma aba de mês (AGOSTO, SETEMBRO...) com as colunas Status, Data, Entrada, Saída, Projeto e Observação")
	}
	return t, nil
}

func (t *Template) readMonth(sh *sheet, month time.Month) *monthSheet {
	k := newCalculator(t.w)
	for _, r := range sh.rows {
		if r.num > 40 {
			return nil
		}
		cols, ok := readHeader(k, r)
		if !ok {
			continue
		}
		ms := &monthSheet{sheet: sh, cols: cols, first: r.num + 1}
		for n := ms.first; ; n++ {
			day, ok := serialDate(k, sh, n, cols.date)
			if !ok || day.Month() != month || ms.last > 0 && day.Year() != ms.month.Year {
				break
			}
			ms.month, ms.last = MonthOf(day), n
		}
		if ms.last == 0 {
			return nil
		}
		return ms
	}
	return nil
}

func readHeader(k *calculator, r *row) (columns, bool) {
	var c columns
	for _, x := range r.cells {
		label := Normalize(k.literal(x).str())
		has := func(prefix string) bool { return strings.HasPrefix(label, prefix) }
		switch {
		case has("STATUS"):
			c.status = x.col
		case has("DATA SAIDA"):
			c.exitDate = x.col
		case label == "DATA":
			c.date = x.col
		case has("ENTRADA MANHA"):
			c.morningIn = x.col
		case has("SAIDA MANHA"):
			c.morningOut = x.col
		case has("ENTRADA TARDE"):
			c.noonIn = x.col
		case has("SAIDA TARDE"):
			c.noonOut = x.col
		case has("TOTAL GERAL"):
			c.total = x.col
		case has("TOTAL") && c.morningTotal == 0:
			c.morningTotal = x.col
		case has("TOTAL"):
			c.noonTotal = x.col
		case has("PROJETO"):
			c.project = x.col
		case has("OBSERVACAO"):
			c.note = x.col
		}
	}
	ok := c.status > 0 && c.date > 0 && c.morningIn > 0 && c.morningOut > 0 && c.morningTotal > 0 &&
		c.noonIn > 0 && c.noonOut > 0 && c.noonTotal > 0 && c.total > 0 && c.project > 0 && c.note > 0
	return c, ok
}

// excelEpoch é o dia 0 do Excel (o calendário dele conta um 29/02/1900 que não
// existiu; de março de 1900 em diante isto está certo).
var excelEpoch = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)

func serialDate(k *calculator, sh *sheet, rowNum, col int) (time.Time, bool) {
	v, err := k.cell(sh, rowNum, col)
	if err != nil || v.kind != kindNumber || v.n < 1 || v.n > 200000 {
		return time.Time{}, false
	}
	return excelEpoch.AddDate(0, 0, int(v.n)), true
}

// Months lista as abas de mês, na ordem do arquivo.
func (t *Template) Months() []MonthInfo {
	k := newCalculator(t.w)
	out := make([]MonthInfo, 0, len(t.months))
	for _, m := range t.months {
		total := 0.0
		for n := m.first; n <= m.last; n++ {
			if v, err := k.cell(m.sheet, n, m.cols.total); err == nil && v.kind == kindNumber {
				total += v.n
			}
		}
		out = append(out, MonthInfo{Month: m.month, Sheet: strings.TrimSpace(m.name), Minutes: int(total*24*60 + 0.5)})
	}
	return out
}

var (
	// Lista suspensa da coluna Projeto: a fórmula e as células em que ela vale.
	reListX14 = regexp.MustCompile(`(?s)<x14:dataValidation\b[^>]*type="list"[^>]*>.*?<x14:formula1>\s*<xm:f>([^<]*)</xm:f>.*?<xm:sqref>([^<]*)</xm:sqref>`)
	reList    = regexp.MustCompile(`(?s)<dataValidation\b([^>]*)>\s*<formula1>([^<]*)</formula1>`)
	reSqref   = regexp.MustCompile(`\bsqref="([^"]*)"`)
)

// Projects lista os projetos que a coluna Projeto aceita, na ordem do modelo.
func (t *Template) Projects() []Project {
	k := newCalculator(t.w)
	panel := t.panelProjects(k)
	var out []Project
	seen := map[string]bool{}
	for _, m := range t.months {
		for _, name := range k.listValues(m) {
			if key := strings.ToLower(name); strings.TrimSpace(name) != "" && !seen[key] {
				seen[key] = true
				out = append(out, Project{Name: name, InPanel: panel == nil || panel[key]})
			}
		}
	}
	return out
}

func (k *calculator) listValues(m *monthSheet) []string {
	inColumn := func(sqref string) bool {
		for _, area := range strings.Fields(sqref) {
			a, b, _ := strings.Cut(area, ":")
			if b == "" {
				b = a
			}
			x, ok1 := parseCellRef(a)
			y, ok2 := parseCellRef(b)
			if ok1 && ok2 && x.col <= m.cols.project && m.cols.project <= y.col && x.row <= m.last && y.row >= m.first {
				return true
			}
		}
		return false
	}
	source := ""
	for _, g := range reListX14.FindAllStringSubmatch(m.tail, -1) {
		if inColumn(g[2]) {
			source = unescaper.Replace(g[1])
		}
	}
	for _, g := range reList.FindAllStringSubmatch(m.tail, -1) {
		if s := reSqref.FindStringSubmatch(g[1]); source == "" && s != nil && strings.Contains(g[1], `type="list"`) && inColumn(s[1]) {
			source = unescaper.Replace(g[2])
		}
	}
	toks := tokenize(strings.TrimPrefix(source, "="))
	if len(toks) != 1 {
		return nil
	}
	if toks[0].kind == tokString { // "Projeto A,Projeto B"
		return strings.Split(toks[0].text, ",")
	}
	sh := k.w.sheet(toks[0].sheet)
	if toks[0].kind != tokRef || sh == nil {
		return nil
	}
	return k.texts(node{area: true, sheet: sh, a: toks[0].a, b: toks[0].b})
}

func (k *calculator) texts(area node) []string {
	var out []string
	_ = area.each(k, func(_, _ int, v value) error {
		if v.kind == kindText || v.kind == kindNumber && v.n != 0 {
			out = append(out, v.str())
		}
		return nil
	})
	return out
}

// Bytes recalcula a planilha e devolve o arquivo.
func (t *Template) Bytes() ([]byte, error) {
	t.updateSummaries()
	newCalculator(t.w).recalculate()
	return t.w.bytes()
}

// ---------- tabela do painel ----------

// summary é a fórmula de matriz do painel que lista mês, projeto, horas e
// porcentagem (LET com FILTER e VSTACK). O Excel guarda a área que ela ocupa,
// então a área precisa crescer junto com a quantidade de linhas.
type summary struct {
	sheet *sheet
	row   *row
	cell  *cell
	list  node // coluna com os projetos
	// hours são, por mês, a aba e as colunas de horas e de projeto.
	months []summaryMonth
}

type summaryMonth struct {
	label         string
	sheet         *sheet
	hours, filter int
}

var (
	reSheetName    = `('(?:[^']|'')+'|[^'!(),\s]+)!`
	reSummaryList  = regexp.MustCompile(`FILTER\(` + reSheetName + `(\$?[A-Z]+\$?\d+:\$?[A-Z]+\$?\d+),`)
	reSummaryMonth = regexp.MustCompile(`SUMIFS\(` + reSheetName + `\$?([A-Z]+):\$?[A-Z]+,` + reSheetName + `\$?([A-Z]+):\$?[A-Z]+,`)
	reSummaryLabel = regexp.MustCompile(`<>"","([^"]+)",""\)`)
)

func unquoteSheet(s string) string {
	if strings.HasPrefix(s, "'") {
		s, _ = scanQuoted(s, '\'')
	}
	return s
}

func (t *Template) summaries() []summary {
	var out []summary
	for _, sh := range t.w.sheets {
		for _, r := range sh.rows {
			for _, c := range r.cells {
				if c.f == nil || !c.f.isArray() || !strings.Contains(c.f.text, "VSTACK(") {
					continue
				}
				if s, ok := t.readSummary(sh, r, c); ok {
					out = append(out, s)
				}
			}
		}
	}
	return out
}

func (t *Template) readSummary(sh *sheet, r *row, c *cell) (summary, bool) {
	s := summary{sheet: sh, row: r, cell: c}
	list := reSummaryList.FindStringSubmatch(c.f.text)
	if list == nil {
		return s, false
	}
	src := t.w.sheet(unquoteSheet(list[1]))
	from, to, _ := strings.Cut(list[2], ":")
	a, ok1 := parseCellRef(from)
	b, ok2 := parseCellRef(to)
	if src == nil || !ok1 || !ok2 {
		return s, false
	}
	s.list = node{area: true, sheet: src, a: a, b: b}
	months := reSummaryMonth.FindAllStringSubmatch(c.f.text, -1)
	labels := reSummaryLabel.FindAllStringSubmatch(c.f.text, -1)
	for i, g := range months {
		m := summaryMonth{sheet: t.w.sheet(unquoteSheet(g[1]))}
		hours, _ := parseCellRef(g[2] + "1")
		filter, _ := parseCellRef(g[4] + "1")
		if m.sheet == nil || !strings.EqualFold(unquoteSheet(g[3]), unquoteSheet(g[1])) {
			return s, false
		}
		m.hours, m.filter, m.label = hours.col, filter.col, m.sheet.name
		if len(labels) == len(months) {
			m.label = labels[i][1]
		}
		s.months = append(s.months, m)
	}
	return s, len(s.months) > 0
}

// panelProjects são os projetos que o painel soma, ou nil se o modelo não tem a
// tabela do painel.
func (t *Template) panelProjects(k *calculator) map[string]bool {
	var out map[string]bool
	for _, s := range t.summaries() {
		if out == nil {
			out = map[string]bool{}
		}
		for _, name := range k.texts(s.list) {
			out[strings.ToLower(name)] = true
		}
	}
	return out
}

// updateSummaries refaz as linhas da tabela do painel e ajusta a área da
// fórmula, que é a mesma do modelo.
func (t *Template) updateSummaries() {
	k := newCalculator(t.w)
	for _, s := range t.summaries() {
		type line struct {
			month, project string
			days           float64
		}
		var lines []line
		total := 0.0
		names := k.texts(s.list)
		ok := true
		for _, m := range s.months {
			seen := map[string]bool{}
			for _, name := range names {
				if key := strings.ToLower(name); seen[key] {
					continue
				} else {
					seen[key] = true
				}
				col := func(c int) node {
					return node{area: true, sheet: m.sheet, a: cellRef{col: c, row: 1}, b: cellRef{col: c, row: 1 << 20}}
				}
				v, err := k.sumIf(col(m.filter), text(name), col(m.hours))
				if err != nil || v.kind != kindNumber {
					ok = false
					break
				}
				total += v.n
				if v.n > 0 {
					lines = append(lines, line{m.label, name, v.n})
				}
			}
		}
		if !ok {
			continue
		}

		from, _, _ := strings.Cut(s.cell.f.attr("ref"), ":")
		at, valid := parseCellRef(from)
		if !valid {
			continue
		}
		const width = 4 // mês, projeto, horas e porcentagem
		// A tabela vai até a próxima célula escrita abaixo dela (o total).
		room := 1
		for ; room < 1<<20-at.row; room++ {
			r := s.sheet.row(at.row + room)
			if r == nil && at.row+room > s.sheet.rows[len(s.sheet.rows)-1].num {
				room = max(room, len(lines))
				break
			}
			if used(r, at.col, width) && at.row+room > lastRow(s.cell.f.attr("ref")) {
				break
			}
		}
		if len(lines) > room {
			lines = lines[:room]
		}
		// Limpa os valores antigos, inclusive os de uma área que encolheu.
		for n := at.row; n <= lastRow(s.cell.f.attr("ref")); n++ {
			for c := at.col; c < at.col+width; c++ {
				if x := s.sheet.row(n).cell(c); x != nil {
					x.typ, x.v, x.hasV, x.inline = "", "", false, ""
				}
			}
		}
		height := max(1, len(lines))
		s.cell.f.setAttr("ref", fmt.Sprintf("%s:%s", at, cellRef{col: at.col + width - 1, row: at.row + height - 1}))
		if len(lines) == 0 {
			for c := at.col; c < at.col+width; c++ {
				s.sheet.ensureRow(at.row).ensure(c).store(text(""))
			}
		}
		for i, l := range lines {
			r := s.sheet.ensureRow(at.row + i)
			r.ensure(at.col).store(text(l.month))
			r.ensure(at.col + 1).store(text(l.project))
			r.ensure(at.col + 2).store(number(l.days))
			r.ensure(at.col + 3).store(number(l.days / total))
		}
		s.sheet.changed = true
	}
}

func lastRow(ref string) int {
	_, to, ok := strings.Cut(ref, ":")
	if !ok {
		to = ref
	}
	r, _ := parseCellRef(to)
	return r.row
}

func used(r *row, col, width int) bool {
	for c := col; c < col+width; c++ {
		if x := r.cell(c); x != nil && (x.f != nil || x.hasV || x.inline != "") {
			return true
		}
	}
	return false
}

func parseNumber(s string) (float64, bool) {
	n, err := strconv.ParseFloat(s, 64)
	return n, err == nil
}
