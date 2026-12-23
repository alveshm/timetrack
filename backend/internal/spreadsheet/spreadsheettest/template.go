// Package spreadsheettest monta um modelo de planilha de horas fictício, com a
// mesma estrutura dos modelos de verdade, para os testes. Modelos reais trazem
// nomes de pessoas e projetos e não entram no repositório.
package spreadsheettest

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"time"
)

// Projetos da lista suspensa. O painel soma os três primeiros.
const (
	Shop    = "Loja Virtual"
	App     = "Aplicativo Móvel"
	Infra   = "Infraestrutura & Redes"
	Support = "Suporte Interno"
)

// O modelo tem dois meses de 2026:
//
//   - NOVEMBRO: uma linha por dia (9 a 38). O dia 3 já está preenchido com 8h.
//   - DEZEMBRO: uma linha por dia, menos o dia 3, que tem uma segunda linha
//     (12) para o turno da noite, sem fórmula de total da manhã. O total do dia
//     21 (linha 30) aponta para a manhã do dia 20, um defeito visto em modelos
//     de verdade.
//
// O PAINEL tem a tabela por mês e projeto (I5, uma fórmula de matriz) e as
// horas por projeto (M14:N16). Projetos e Resumo ficam escondidas.
const (
	November = "NOVEMBRO"
	December = "DEZEMBRO"
	Panel    = "PAINEL DE ACOMPANHAMENTO"
)

// Template devolve o arquivo .xlsx.
func Template() []byte {
	nov, novLast := month(time.November)
	dec, decLast := month(time.December)
	sheets := []struct{ name, state, xml string }{
		{Panel, "", panel(novLast, decLast)},
		{November, "", nov},
		{December, "", dec},
		{"Projetos", ` state="hidden"`, projects()},
	}

	var types, rels, list strings.Builder
	files := map[string]string{}
	for i, s := range sheets {
		n := i + 1
		fmt.Fprintf(&types, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`, n)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet%d.xml"/>`, n, n)
		fmt.Fprintf(&list, `<sheet name="%s" sheetId="%d"%s r:id="rId%d"/>`, s.name, n, s.state, n)
		files[fmt.Sprintf("xl/worksheets/sheet%d.xml", n)] = s.xml
	}
	files["[Content_Types].xml"] = header + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
		`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
		`<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>` +
		`<Override PartName="/xl/calcChain.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.calcChain+xml"/>` +
		types.String() + `</Types>`
	files["_rels/.rels"] = header + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`
	files["xl/_rels/workbook.xml.rels"] = header + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		rels.String() +
		`<Relationship Id="rId91" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`<Relationship Id="rId92" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/>` +
		`<Relationship Id="rId93" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/calcChain" Target="calcChain.xml"/></Relationships>`
	files["xl/workbook.xml"] = header + `<workbook xmlns="` + mainNS + `" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>` + list.String() +
		`</sheets><definedNames><definedName name="_xlnm.Print_Area" localSheetId="2">` + fmt.Sprintf("DEZEMBRO!$A$1:$N$%d", decLast+4) +
		`</definedName><definedName name="_xlnm.Print_Titles" localSheetId="2">DEZEMBRO!$8:$8</definedName></definedNames><calcPr calcId="191028"/></workbook>`
	files["xl/sharedStrings.xml"] = header + `<sst xmlns="` + mainNS + `" count="1" uniqueCount="1"><si><t>Dia útil</t></si></sst>`
	files["xl/calcChain.xml"] = header + `<calcChain xmlns="` + mainNS + `"><c r="G9" i="2"/></calcChain>`
	files["xl/styles.xml"] = styles

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := []string{"[Content_Types].xml", "_rels/.rels", "xl/workbook.xml", "xl/_rels/workbook.xml.rels", "xl/sharedStrings.xml", "xl/calcChain.xml", "xl/styles.xml"}
	for i := range sheets {
		names = append(names, fmt.Sprintf("xl/worksheets/sheet%d.xml", i+1))
	}
	for _, name := range names {
		f, err := zw.Create(name)
		if err == nil {
			_, err = f.Write([]byte(files[name]))
		}
		if err != nil {
			panic(err)
		}
	}
	if err := zw.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

const (
	header = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	mainNS = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"

	// Estilos: 1 data, 2 hora, 3 duração, 4 porcentagem.
	styles = header + `<styleSheet xmlns="` + mainNS + `"><numFmts count="2"><numFmt numFmtId="164" formatCode="[h]:mm"/><numFmt numFmtId="165" formatCode="dd/mm/yyyy"/></numFmts>` +
		`<fonts count="1"><font><sz val="11"/><name val="Calibri"/></font></fonts>` +
		`<fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills>` +
		`<borders count="1"><border/></borders><cellStyleXfs count="1"><xf/></cellStyleXfs>` +
		`<cellXfs count="5"><xf xfId="0"/><xf numFmtId="165" applyNumberFormat="1" xfId="0"/><xf numFmtId="20" applyNumberFormat="1" xfId="0"/>` +
		`<xf numFmtId="164" applyNumberFormat="1" xfId="0"/><xf numFmtId="10" applyNumberFormat="1" xfId="0"/></cellXfs></styleSheet>`
)

// escape escreve como o Excel: aspas e quebras de linha ficam como estão.
var escape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace

func str(ref, s string) string {
	return fmt.Sprintf(`<c r="%s" t="inlineStr"><is><t>%s</t></is></c>`, ref, escape(s))
}

func num(ref string, style int, v string) string {
	return fmt.Sprintf(`<c r="%s" s="%d"><v>%s</v></c>`, ref, style, v)
}

func fx(ref string, style int, f string) string {
	return fmt.Sprintf(`<c r="%s" s="%d"><f>%s</f></c>`, ref, style, escape(f))
}

func blank(ref string, style int) string { return fmt.Sprintf(`<c r="%s" s="%d"/>`, ref, style) }

func rowXML(n int, cells ...string) string {
	return fmt.Sprintf(`<row r="%d" ht="15" customHeight="1">%s</row>`, n, strings.Join(cells, ""))
}

func sheetXML(dimension string, rows []string, tail string) string {
	return header + `<worksheet xmlns="` + mainNS + `"><dimension ref="` + dimension + `"/><sheetData>` +
		strings.Join(rows, "") + `</sheetData>` + tail + `</worksheet>`
}

// month monta a aba de um mês e devolve também a última linha com data.
func month(m time.Month) (string, int) {
	first := time.Date(2026, m, 1, 0, 0, 0, 0, time.UTC)
	epoch := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	days := first.AddDate(0, 1, -1).Day()

	var body []string
	n := 9
	line := func(day int, second bool) {
		at := func(col string) string { return fmt.Sprintf("%s%d", col, n) }
		date := num(at("D"), 1, fmt.Sprint(int(first.AddDate(0, 0, day-1).Sub(epoch).Hours()/24)))
		if second {
			body = append(body, rowXML(n, blank(at("B"), 0), date,
				blank(at("E"), 2), blank(at("F"), 2), blank(at("G"), 3), blank(at("H"), 2), blank(at("I"), 2),
				fx(at("J"), 3, fmt.Sprintf("MOD(I%d-H%d,1)", n, n)), blank(at("K"), 1),
				fx(at("L"), 3, fmt.Sprintf("SUM(G%d+J%d)", n, n)), blank(at("M"), 0), blank(at("N"), 0)))
			n++
			return
		}
		status := blank(at("B"), 0)
		hours := [4]string{"0", "0", "0", "0"}
		project, note := blank(at("M"), 0), blank(at("N"), 0)
		if m == time.November && day == 3 {
			status = fmt.Sprintf(`<c r="%s" t="s"><v>0</v></c>`, at("B"))
			hours = [4]string{"0.33333333333333331", "0.5", "0.54166666666666663", "0.70833333333333337"}
			project, note = str(at("M"), Shop), str(at("N"), "Manhã: preenchido à mão. Tarde: preenchido à mão.")
		}
		morning := n
		if m == time.December && day == 21 {
			morning = n - 1
		}
		body = append(body, rowXML(n, status, date,
			num(at("E"), 2, hours[0]), num(at("F"), 2, hours[1]), fx(at("G"), 3, fmt.Sprintf("(F%d-E%d)", n, n)),
			num(at("H"), 2, hours[2]), num(at("I"), 2, hours[3]), fx(at("J"), 3, fmt.Sprintf("(I%d-H%d)", n, n)),
			fx(at("K"), 1, fmt.Sprintf(`IF(OR($D%[1]d="",$H%[1]d="",$I%[1]d="",$H%[1]d=0,$I%[1]d=0),"",$D%[1]d+IF($I%[1]d<$H%[1]d,1,0))`, n)),
			fx(at("L"), 3, fmt.Sprintf("SUM(G%d+J%d)", morning, n)), project, note))
		n++
	}
	for d := 1; d <= days; d++ {
		line(d, false)
		if m == time.December && d == 3 {
			line(d, true)
		}
	}
	last := n - 1

	var head []string
	head = append(head, rowXML(4, str("B4", "TOTAL DO MÊS"), fx("L4", 3, fmt.Sprintf("SUM(L9:L%d)", last))))
	labels := []string{"Status", "Dia", "Data", "Entrada Manhã", "Saída Manhã", "Total", "Entrada Tarde", "Saída Tarde", "Total", "Data Saída", "Total Geral", "Projeto", "Observação e Atividades"}
	var cells []string
	for i, l := range labels {
		cells = append(cells, str(fmt.Sprintf("%c8", 'B'+i), l))
	}
	head = append(head, rowXML(8, cells...))
	foot := rowXML(last+2, str(fmt.Sprintf("B%d", last+2), "TOTAL DE HORAS"), fx(fmt.Sprintf("L%d", last+2), 3, fmt.Sprintf("SUM(L9:L%d)", last)))

	area := func(col string) string { return fmt.Sprintf("%s9:%s%d", col, col, last) }
	tail := `<sheetProtection sheet="1" objects="1" scenarios="1"/><mergeCells count="1"><mergeCell ref="` + fmt.Sprintf("B%d:D%d", last+2, last+2) + `"/></mergeCells>` +
		`<conditionalFormatting sqref="` + area("L") + `"><cfRule type="expression" priority="1"><formula>L9&gt;0</formula></cfRule></conditionalFormatting>` +
		`<dataValidations count="1"><dataValidation type="list" allowBlank="1" sqref="` + area("B") + `"><formula1>"Dia útil,Fim de semana,Feriado,Férias/Licença,Atestado"</formula1></dataValidation></dataValidations>` +
		`<extLst><ext uri="{CCE6A557-97BC-4b89-ADB6-D9C93CAAB3DF}" xmlns:x14="http://schemas.microsoft.com/office/spreadsheetml/2009/9/main">` +
		`<x14:dataValidations count="1" xmlns:xm="http://schemas.microsoft.com/office/excel/2006/main"><x14:dataValidation type="list" allowBlank="1">` +
		`<x14:formula1><xm:f>Projetos!$B$2:$B$10</xm:f></x14:formula1><xm:sqref>` + area("M") + `</xm:sqref></x14:dataValidation></x14:dataValidations></ext></extLst>`
	return sheetXML(fmt.Sprintf("B4:N%d", last+2), append(append(head, body...), foot), tail), last
}

func projects() string {
	rows := []string{rowXML(1, str("B1", "Projeto"))}
	for i, p := range []string{Shop, App, Infra, Support} {
		rows = append(rows, rowXML(i+2, str(fmt.Sprintf("B%d", i+2), p)))
	}
	return sheetXML("B1:B5", rows, "")
}

func panel(novLast, decLast int) string {
	table := `IFERROR(_xlfn.LET(
_xlpm.lista,_xlfn.UNIQUE(_xlfn._xlws.FILTER('PAINEL DE ACOMPANHAMENTO'!$M$14:$M$16,'PAINEL DE ACOMPANHAMENTO'!$M$14:$M$16<>"")),
_xlpm.hNov,SUMIFS(NOVEMBRO!$L:$L,NOVEMBRO!$M:$M,_xlpm.lista),
_xlpm.hDez,SUMIFS(DEZEMBRO!$L:$L,DEZEMBRO!$M:$M,_xlpm.lista),
_xlpm.total,SUM(_xlpm.hNov)+SUM(_xlpm.hDez),
_xlpm.todos,_xlfn.VSTACK(
_xlfn.HSTACK(IF(_xlpm.lista<>"","Novembro",""),_xlpm.lista,_xlpm.hNov,_xlpm.hNov/_xlpm.total),
_xlfn.HSTACK(IF(_xlpm.lista<>"","Dezembro",""),_xlpm.lista,_xlpm.hDez,_xlpm.hDez/_xlpm.total)),
_xlfn._xlws.FILTER(_xlpm.todos,INDEX(_xlpm.todos,0,3)>0)),"")`
	rows := []string{
		rowXML(4, str("B4", "TOTAL GERAL"), str("I4", "Mês"), str("J4", "Projeto"), str("K4", "Horas"), str("L4", "%")),
		// A área da matriz só tem uma linha: o modelo foi salvo com um mês.
		rowXML(5, fx("B5", 3, "SUM(N14:N16)"), `<c r="I5" t="str"><f t="array" ref="I5:L5">`+escape(table)+`</f><v>Novembro</v></c>`,
			`<c r="J5" t="str"><v>`+Shop+`</v></c>`, num("K5", 3, "0.33333333333333331"), num("L5", 4, "1")),
	}
	for i := range 3 {
		n := 14 + i
		rows = append(rows, rowXML(n,
			fx(fmt.Sprintf("M%d", n), 0, fmt.Sprintf("Projetos!B%d", i+2)),
			fx(fmt.Sprintf("N%d", n), 3, fmt.Sprintf(
				"SUMIF(NOVEMBRO!$M$9:$M$%[2]d,$M%[1]d,NOVEMBRO!$L$9:$L$%[2]d)+SUMIF(DEZEMBRO!$M$9:$M$%[3]d,$M%[1]d,DEZEMBRO!$L$9:$L$%[3]d)",
				n, novLast, decLast))))
	}
	return sheetXML("B4:N16", rows, "")
}
