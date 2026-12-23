package spreadsheet

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alveshm/timetrack/backend/internal/spreadsheet/spreadsheettest"
)

var (
	november = Month{2026, time.November}
	december = Month{2026, time.December}
)

func open(t *testing.T, data []byte) *Template {
	t.Helper()
	tp, err := Open(data)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return tp
}

func saoPaulo(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// parts lê os arquivos internos da planilha e confere se o XML está inteiro.
func parts(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(b)
		dec := xml.NewDecoder(bytes.NewReader(b))
		for {
			if _, err := dec.Token(); err == io.EOF {
				break
			} else if err != nil {
				t.Fatalf("%s: %v", f.Name, err)
			}
		}
	}
	return out
}

// rebuild troca o conteúdo de alguns arquivos internos do modelo.
func rebuild(t *testing.T, change func(name, content string) string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range parts(t, spreadsheettest.Template()) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, change(name, content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOpen(t *testing.T) {
	tp := open(t, spreadsheettest.Template())
	months := []MonthInfo{{november, "NOVEMBRO", 480}, {december, "DEZEMBRO", 0}}
	if got := tp.Months(); !slices.Equal(got, months) {
		t.Errorf("meses = %+v, quero %+v", got, months)
	}
	projects := []Project{
		{spreadsheettest.Shop, true}, {spreadsheettest.App, true}, {spreadsheettest.Infra, true},
		{spreadsheettest.Support, false},
	}
	if got := tp.Projects(); !slices.Equal(got, projects) {
		t.Errorf("projetos = %+v, quero %+v", got, projects)
	}
}

func TestOpenRejectsOtherFiles(t *testing.T) {
	nested := strings.Repeat("(", 1<<20) + "46327" + strings.Repeat(")", 1<<20)
	for name, tc := range map[string]struct {
		data []byte
		want string
	}{
		"não é zip": {[]byte("nome;horas"), "não é uma planilha"},
		"sem aba de mês": {rebuild(t, func(name, s string) string {
			if name == workbookPart {
				s = strings.NewReplacer(`"NOVEMBRO"`, `"Plan1"`, `"DEZEMBRO"`, `"Plan2"`).Replace(s)
			}
			return s
		}), "nenhuma aba de mês"},
		"sem as colunas": {rebuild(t, func(name, s string) string {
			return strings.ReplaceAll(s, "Entrada Manhã", "Início")
		}), "nenhuma aba de mês"},
		"mês repetido": {rebuild(t, func(name, s string) string {
			if name == workbookPart {
				s = strings.Replace(s, `"Projetos"`, `"DEZEMBRO 2"`, 1)
				s = strings.Replace(s, `r:id="rId4"`, `r:id="rId3"`, 1)
			}
			return s
		}), "do mesmo mês"},
		"linhas fora de ordem": {rebuild(t, func(name, s string) string {
			return strings.Replace(s, `<row r="10"`, `<row r="4"`, 1)
		}), "fora de ordem"},
		// Uma data montada de propósito com um milhão de parênteses não pode
		// estourar a pilha e derrubar a API.
		"fórmula sem fim": {rebuild(t, func(name, s string) string {
			for _, day := range []string{"46327", "46357"} {
				s = strings.Replace(s, `<c r="D9" s="1"><v>`+day+`</v></c>`, `<c r="D9" s="1"><f>`+nested+`</f></c>`, 1)
			}
			return s
		}), "nenhuma aba de mês"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Open(tc.data)
			var bad *TemplateError
			if !errors.As(err, &bad) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("erro = %v, quero %q", err, tc.want)
			}
		})
	}
}

// decemberEntries junta os casos difíceis de um mês: 35 horas.
func decemberEntries(loc *time.Location) []Entry {
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	shop, app, infra, support := spreadsheettest.Shop, spreadsheettest.App, spreadsheettest.Infra, spreadsheettest.Support
	return []Entry{
		{at(1, 8, 0), at(1, 10, 0), shop, "carrinho (card LOJA-1)"},
		{at(1, 10, 0), at(1, 12, 0), shop, "daily"},
		{at(1, 13, 0), at(1, 17, 0), shop, "carrinho (card LOJA-1)"},
		// A segunda linha do dia 3 já existe no modelo.
		{at(3, 9, 0), at(3, 12, 0), shop, "a"},
		{at(3, 13, 0), at(3, 18, 0), shop, "b"},
		{at(3, 23, 0), at(4, 3, 0), shop, "implantação"},
		// Sábado, numa linha em que a conta do modelo não prevê a virada do dia.
		{at(5, 22, 0), at(6, 2, 0), infra, "manutenção"},
		// Três projetos no dia: faltam duas linhas.
		{at(10, 9, 0), at(10, 10, 0), shop, "x"},
		{at(10, 10, 0), at(10, 11, 0), app, "y"},
		{at(10, 14, 0), at(10, 15, 0), support, "z"},
		// O total do dia 21 aponta para a linha de cima.
		{at(20, 8, 0), at(20, 9, 0), shop, "domingo"},
		{at(21, 8, 0), at(21, 12, 0), shop, "c"},
		{at(21, 13, 0), at(21, 16, 0), shop, "d"},
	}
}

func fillDecember(t *testing.T, template []byte) []byte {
	t.Helper()
	loc := saoPaulo(t)
	tp := open(t, template)
	rows := BuildRows(decemberEntries(loc), loc, november.First(loc))
	if err := tp.Fill(december, rows[december]); err != nil {
		t.Fatal(err)
	}
	out, err := tp.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFill(t *testing.T) {
	out := fillDecember(t, spreadsheettest.Template())
	tp := open(t, out)
	if got := tp.Months()[1].Minutes; got != 35*60 {
		t.Errorf("dezembro = %d min, quero %d", got, 35*60)
	}

	// Aqui valem os valores gravados no arquivo, não os recalculados: é o que
	// aparece antes de alguém abrir a planilha no Excel.
	k := newCalculator(tp.w)
	const hour = 1.0 / 24
	for _, tc := range []struct {
		sheet, ref string
		want       any
	}{
		{spreadsheettest.December, "B9", "Dia útil"},
		{spreadsheettest.December, "E9", 8 * hour},
		{spreadsheettest.December, "I9", 17 * hour},
		{spreadsheettest.December, "G9", 4 * hour},
		{spreadsheettest.December, "J9", 4 * hour},
		{spreadsheettest.December, "K9", 46357.0},
		{spreadsheettest.December, "L9", 8 * hour},
		{spreadsheettest.December, "M9", spreadsheettest.Shop},
		{spreadsheettest.December, "N9", "Manhã: carrinho (card LOJA-1); daily. Tarde: carrinho (card LOJA-1)."},
		// Dia sem horas fica como no modelo.
		{spreadsheettest.December, "E10", 0.0},
		{spreadsheettest.December, "L10", 0.0},
		{spreadsheettest.December, "L11", 8 * hour},
		{spreadsheettest.December, "B12", nil},
		{spreadsheettest.December, "H12", 23 * hour},
		{spreadsheettest.December, "I12", 3 * hour},
		{spreadsheettest.December, "J12", 4 * hour},
		{spreadsheettest.December, "L12", 4 * hour},
		{spreadsheettest.December, "N12", "implantação."},
		{spreadsheettest.December, "B14", "Fim de semana"},
		{spreadsheettest.December, "K14", 46362.0}, // terminou no dia 6
		{spreadsheettest.December, "L14", 4 * hour},
		// Dia 10: a linha 19 do modelo e as duas novas, na mesma data.
		{spreadsheettest.December, "D19", 46366.0},
		{spreadsheettest.December, "D20", 46366.0},
		{spreadsheettest.December, "D21", 46366.0},
		{spreadsheettest.December, "D22", 46367.0},
		{spreadsheettest.December, "B20", nil},
		{spreadsheettest.December, "M20", spreadsheettest.App},
		{spreadsheettest.December, "M21", spreadsheettest.Support},
		{spreadsheettest.December, "L21", hour},
		// Dia 21, duas linhas abaixo de onde estava, sem a hora do dia 20.
		{spreadsheettest.December, "D32", 46377.0},
		{spreadsheettest.December, "L32", 7 * hour},
		{spreadsheettest.December, "B36", "Feriado"},
		{spreadsheettest.December, "N36", "Feriado nacional de Natal."},
		{spreadsheettest.December, "L4", 35 * hour},
		{spreadsheettest.December, "L44", 35 * hour},
		// O painel não soma o projeto que ficou fora da lista dele.
		{spreadsheettest.Panel, "N14", (8 + 29) * hour},
		{spreadsheettest.Panel, "N15", hour},
		{spreadsheettest.Panel, "N16", 4 * hour},
		{spreadsheettest.Panel, "B5", 42 * hour},
		{spreadsheettest.Panel, "I5", "Novembro"},
		{spreadsheettest.Panel, "K5", 8 * hour},
		{spreadsheettest.Panel, "L5", 8.0 / 42},
		{spreadsheettest.Panel, "I6", "Dezembro"},
		{spreadsheettest.Panel, "J6", spreadsheettest.Shop},
		{spreadsheettest.Panel, "K6", 29 * hour},
		{spreadsheettest.Panel, "J8", spreadsheettest.Infra},
		{spreadsheettest.Panel, "K8", 4 * hour},
		{spreadsheettest.Panel, "I9", nil},
	} {
		ref, _ := parseCellRef(tc.ref)
		var got, want value
		if c := tp.w.sheet(tc.sheet).row(ref.row).cell(ref.col); c != nil {
			got = k.literal(c)
		}
		switch v := tc.want.(type) {
		case string:
			want = text(v)
		case float64:
			want = number(v)
		}
		if !same(got, want) {
			t.Errorf("%s!%s = %+v, quero %+v", tc.sheet, tc.ref, got, want)
		}
	}
}

func TestFillKeepsTheTemplate(t *testing.T) {
	// O modelo fictício não traz o resultado das fórmulas, como o Excel grava.
	saved, err := open(t, spreadsheettest.Template()).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	before, after := parts(t, saved), parts(t, fillDecember(t, saved))

	// As abas que não mudaram saem byte a byte iguais.
	for _, name := range []string{"xl/worksheets/sheet2.xml", "xl/worksheets/sheet4.xml", "xl/styles.xml"} {
		if before[name] != after[name] {
			t.Errorf("%s mudou", name)
		}
	}
	if _, ok := after["xl/calcChain.xml"]; ok || strings.Contains(after["[Content_Types].xml"], "calcChain") {
		t.Error("o calcChain do modelo não vale mais e precisa sair")
	}
	contains := func(name string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(after[name], w) {
				t.Errorf("%s não tem %s", name, w)
			}
		}
	}
	contains("xl/workbook.xml", `fullCalcOnLoad="1"`, `DEZEMBRO!$A$1:$N$46<`, `DEZEMBRO!$8:$8`)
	// As duas linhas novas entram em tudo o que cobria a tabela.
	contains("xl/worksheets/sheet3.xml",
		`<dimension ref="B4:N44"/>`, `<f>SUM(L9:L42)</f>`, `sqref="L9:L42"`, `sqref="B9:B42"`,
		`<xm:sqref>M9:M42</xm:sqref>`, `<mergeCell ref="B44:D44"/>`, `<xm:f>Projetos!$B$2:$B$10</xm:f>`,
		`<sheetProtection sheet="1" objects="1" scenarios="1"/>`,
		`<f>MOD(I14-H14,1)</f>`, `<f>(F12-E12)</f>`, `<f>SUM(G32+J32)</f>`)
	contains("xl/worksheets/sheet1.xml",
		`<f t="array" ref="I5:L8">`,
		`SUMIF(NOVEMBRO!$M$9:$M$38,$M14,NOVEMBRO!$L$9:$L$38)+SUMIF(DEZEMBRO!$M$9:$M$42,$M14,DEZEMBRO!$L$9:$L$42)`)
	table := func(s string) string {
		_, s, _ = strings.Cut(s, `<f t="array"`)
		_, s, _ = strings.Cut(s, ">")
		s, _, _ = strings.Cut(s, "</f>")
		return s
	}
	if a, b := table(before["xl/worksheets/sheet1.xml"]), table(after["xl/worksheets/sheet1.xml"]); a != b || a == "" {
		t.Errorf("a fórmula da tabela do painel mudou:\n%s\n%s", a, b)
	}
}

func TestFillReplacesTheMonth(t *testing.T) {
	tp := open(t, spreadsheettest.Template())
	if err := tp.Fill(november, nil); err != nil {
		t.Fatal(err)
	}
	out, err := tp.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	tp = open(t, out)
	if got := tp.Months()[0].Minutes; got != 0 {
		t.Errorf("novembro ficou com %d min do modelo", got)
	}
	if err := tp.Fill(Month{2026, time.July}, nil); err == nil {
		t.Error("julho não existe no modelo")
	}
	if err := tp.Fill(november, map[int][]Row{31: {{Note: "x"}}}); err == nil {
		t.Error("31 de novembro não existe")
	}
}

func TestBuildRows(t *testing.T) {
	loc := saoPaulo(t)
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) }
	iv := func(h1, m1, h2, m2 int) *Interval { return &Interval{h1*60 + m1, h2*60 + m2} }
	for name, tc := range map[string]struct {
		entries []Entry
		month   Month
		day     int
		want    []Row
	}{
		"junta encostados do mesmo projeto": {
			[]Entry{{at(1, 10, 0), at(1, 12, 0), "A", "dois"}, {at(1, 8, 0), at(1, 10, 0), "A", "um."}},
			december, 1,
			[]Row{{Morning: iv(8, 0, 12, 0), Project: "A", Note: "Manhã: um; dois."}},
		},
		"segundos do timer não abrem buraco": {
			[]Entry{
				{at(1, 8, 0).Add(12 * time.Second), at(1, 9, 30).Add(5 * time.Second), "A", "um"},
				{at(1, 9, 30).Add(20 * time.Second), at(1, 11, 0).Add(-8 * time.Second), "A", "um"},
			},
			december, 1,
			[]Row{{Morning: iv(8, 0, 11, 0), Project: "A", Note: "Manhã: um."}},
		},
		"sem almoço divide ao meio-dia": {
			[]Entry{{at(1, 9, 0), at(1, 11, 0), "A", "um"}, {at(1, 11, 0), at(1, 15, 0), "A", "dois"}},
			december, 1,
			[]Row{{iv(9, 0, 12, 0), iv(12, 0, 15, 0), "A", "Manhã: um; dois. Tarde: dois."}},
		},
		"até 13:00 é manhã": {
			[]Entry{{at(1, 9, 0), at(1, 13, 0), "A", "um"}, {at(1, 14, 0), at(1, 15, 0), "A", "dois"}},
			december, 1,
			[]Row{{iv(9, 0, 13, 0), iv(14, 0, 15, 0), "A", "Manhã: um. Tarde: dois."}},
		},
		"pausas e outros projetos abrem linhas": {
			[]Entry{
				{at(1, 8, 0), at(1, 9, 0), "A", "um"}, {at(1, 10, 0), at(1, 11, 0), "A", "dois"},
				{at(1, 11, 0), at(1, 12, 0), "B", "três"}, {at(1, 13, 0), at(1, 14, 0), "A", "quatro"},
			},
			december, 1,
			[]Row{
				{iv(8, 0, 9, 0), iv(13, 0, 14, 0), "A", "Manhã: um. Tarde: quatro."},
				{Morning: iv(10, 0, 11, 0), Project: "A", Note: "Manhã: dois."},
				{Morning: iv(11, 0, 12, 0), Project: "B", Note: "Manhã: três."},
			},
		},
		"turno da noite fica no dia em que começou": {
			[]Entry{{at(1, 14, 0), at(1, 18, 0), "A", "um"}, {at(1, 23, 0), at(2, 3, 0), "A", "dois"}},
			december, 1,
			[]Row{
				{Afternoon: iv(14, 0, 18, 0), Project: "A", Note: "Tarde: um."},
				{Afternoon: iv(23, 0, 27, 0), Project: "A", Note: "dois."},
			},
		},
		"o que vem antes do primeiro mês é cortado": {
			[]Entry{{time.Date(2026, 10, 31, 22, 0, 0, 0, loc), time.Date(2026, 11, 1, 2, 0, 0, 0, loc), "A", "um"}},
			november, 1,
			[]Row{{Morning: iv(0, 0, 2, 0), Project: "A", Note: "Manhã: um."}},
		},
		"o dia é o do fuso da pessoa": {
			[]Entry{{time.Date(2026, 12, 2, 0, 30, 0, 0, time.UTC), time.Date(2026, 12, 2, 1, 30, 0, 0, time.UTC), "A", "um"}},
			december, 1,
			[]Row{{Afternoon: iv(21, 30, 22, 30), Project: "A", Note: "um."}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := BuildRows(tc.entries, loc, november.First(loc))[tc.month][tc.day]
			if len(got) != len(tc.want) {
				t.Fatalf("%d linhas, quero %d: %+v", len(got), len(tc.want), got)
			}
			show := func(i *Interval) Interval {
				if i == nil {
					return Interval{}
				}
				return *i
			}
			for i, w := range tc.want {
				g := got[i]
				if show(g.Morning) != show(w.Morning) || show(g.Afternoon) != show(w.Afternoon) || g.Project != w.Project || g.Note != w.Note {
					t.Errorf("linha %d = %+v %+v %q %q\nquero %+v %+v %q %q", i,
						show(g.Morning), show(g.Afternoon), g.Project, g.Note,
						show(w.Morning), show(w.Afternoon), w.Project, w.Note)
				}
			}
		})
	}
}

func TestCalculator(t *testing.T) {
	k := newCalculator(open(t, spreadsheettest.Template()).w)
	sh := k.w.sheet(spreadsheettest.November)
	for f, want := range map[string]value{
		"1+2*3-4/2":                 number(5),
		"-2^2":                      number(4), // no Excel o sinal vem antes da potência
		"MOD(3/24-23/24,1)*24":      number(4),
		`IF(OR(1=2,"a"="A"),"s",0)`: text("s"),
		`IFERROR(1/0,"")`:           text(""),
		"SUM(L9:L38)*24":            number(8),
		"SUMIF(NOVEMBRO!$M$9:$M$38,Projetos!B2,L9:L38)*24": number(8),
		`COUNTIF(L9:L38,">0")`:                             number(1),
		"AND(L11>0,L12=0)":                                 boolean(true),
		`"a"&1`:                                            text("a1"),
		"1/0":                                              xlError("#DIV/0!"),
	} {
		if got, err := k.formula(sh, f); err != nil || !same(got, want) {
			t.Errorf("%s = %+v (%v), quero %+v", f, got, err, want)
		}
	}
	for _, f := range []string{"VLOOKUP(1,A1:B2,2)", "SUM(", "1+", "Tabela1[Horas]", "SUM(Outra!A1)"} {
		if _, err := k.formula(sh, f); err == nil {
			t.Errorf("%s devia ficar para o Excel calcular", f)
		}
	}
}

// Uma célula que depende de cem mil outras não pode estourar a pilha.
func TestCalculatorStopsLongChains(t *testing.T) {
	sh := &sheet{name: "A"}
	for i := range 100_000 {
		sh.rows = append(sh.rows, &row{num: i + 1, cells: []*cell{{col: 1, f: &formula{text: fmt.Sprintf("A%d+1", i+2)}}}})
	}
	k := newCalculator(&workbook{sheets: []*sheet{sh}})
	if _, err := k.cell(sh, 1, 1); err == nil {
		t.Error("devia desistir")
	}
	if v, err := k.cell(sh, 99_000, 1); err != nil || v.n != 1001 {
		t.Errorf("A99000 = %+v (%v)", v, err)
	}
}

func TestShiftFormula(t *testing.T) {
	for _, tc := range []struct{ in, own, want string }{
		{"SUM(L9:L40)", "DEZEMBRO", "SUM(L9:L41)"},
		{"SUM(L9:L20)", "DEZEMBRO", "SUM(L9:L21)"}, // a linha nova entra no fim do intervalo
		{"SUM(G20+J20)", "DEZEMBRO", "SUM(G20+J20)"},
		{"$L$21+L22", "DEZEMBRO", "$L$22+L23"},
		{"L30+DEZEMBRO!L30", "PAINEL", "L30+DEZEMBRO!L31"},
		{`SUMIFS('DEZEMBRO'!$L:$L,DEZEMBRO!$M:$M,"L30")`, "PAINEL", `SUMIFS('DEZEMBRO'!$L:$L,DEZEMBRO!$M:$M,"L30")`},
	} {
		if got := shiftFormula(tc.in, tc.own, "DEZEMBRO", 20); got != tc.want {
			t.Errorf("%s = %s, quero %s", tc.in, got, tc.want)
		}
	}
}

func TestNationalHoliday(t *testing.T) {
	for date, want := range map[string]bool{
		"2026-01-01": true, "2026-04-03": true, "2026-04-21": true, "2026-09-07": true, "2026-11-20": true, "2026-12-25": true,
		"2027-03-26": true, "2026-12-24": false, "2026-06-11": false,
	} {
		d, err := time.Parse(time.DateOnly, date)
		if err != nil {
			t.Fatal(err)
		}
		if got := nationalHoliday(d) != ""; got != want {
			t.Errorf("%s: feriado = %v, quero %v", date, got, want)
		}
	}
}
