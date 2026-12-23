package spreadsheet

import (
	"encoding/xml"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Interval é um período em minutos desde a meia-noite do dia da linha. End
// passa de 1440 quando o turno termina no dia seguinte.
type Interval struct{ Start, End int }

// Minutes é a duração.
func (i Interval) Minutes() int { return i.End - i.Start }

// Row é uma linha preenchida da planilha.
type Row struct {
	Morning, Afternoon *Interval
	Project            string
	Note               string
}

// Minutes é o total da linha.
func (r Row) Minutes() int {
	n := 0
	for _, i := range []*Interval{r.Morning, r.Afternoon} {
		if i != nil {
			n += i.Minutes()
		}
	}
	return n
}

const (
	statusWorkday = "Dia útil"
	statusWeekend = "Fim de semana"
	statusHoliday = "Feriado"
)

// Fill troca as horas de um mês do modelo pelas linhas de days (dia do mês ->
// linhas). Dias sem linhas ficam sem horas. Quando um dia precisa de mais
// linhas do que o modelo tem, elas entram logo abaixo, e os totais, o painel e
// as validações passam a incluí-las.
func (t *Template) Fill(month Month, days map[int][]Row) error {
	i := slices.IndexFunc(t.months, func(m *monthSheet) bool { return m.month == month })
	if i < 0 {
		return templateErrorf("o modelo não tem a aba de %s", month)
	}
	m := t.months[i]
	k := newCalculator(t.w)
	m.changed = true

	group := m.byDay(k)
	for day, rows := range days {
		if len(rows) > 0 && len(group[day]) == 0 {
			return templateErrorf("a aba %s do modelo não tem a linha do dia %d", strings.TrimSpace(m.name), day)
		}
	}
	for day, rows := range days {
		for extra := len(rows) - len(group[day]); extra > 0; extra-- {
			nums := m.byDay(k)[day]
			t.insertRow(m, nums[len(nums)-1])
		}
	}
	group = m.byDay(k)

	patterns := m.patterns()
	date := month.First(time.UTC)
	for day, nums := range group {
		rows := days[day]
		for i, n := range nums {
			r := m.row(n)
			m.repair(r, patterns, i < len(rows))
			if i < len(rows) {
				t.write(m, r, rows[i])
				continue
			}
			for _, c := range []int{m.cols.morningIn, m.cols.morningOut, m.cols.noonIn, m.cols.noonOut} {
				resetTime(r.cell(c))
			}
			resetText(r.cell(m.cols.project))
			// A observação de um dia sem horas só fica se explicar a ausência
			// (feriado, férias, atestado).
			if i > 0 || len(rows) > 0 || !isAbsence(k.statusOf(m, r)) {
				resetText(r.cell(m.cols.note))
			}
		}
		t.setStatus(k, m, m.row(nums[0]), date.AddDate(0, 0, day-1), len(rows) > 0)
	}
	return nil
}

// byDay devolve as linhas de cada dia do mês.
func (m *monthSheet) byDay(k *calculator) map[int][]int {
	out := map[int][]int{}
	for n := m.first; n <= m.last; n++ {
		if day, ok := serialDate(k, m.sheet, n, m.cols.date); ok {
			out[day.Day()] = append(out[day.Day()], n)
		}
	}
	return out
}

func (k *calculator) statusOf(m *monthSheet, r *row) string {
	c := r.cell(m.cols.status)
	if c == nil {
		return ""
	}
	return strings.TrimSpace(k.literal(c).str())
}

func isAbsence(status string) bool {
	return status != "" && status != statusWorkday && status != statusWeekend
}

// setStatus preenche o Status da primeira linha do dia quando o modelo o deixou
// em branco. O que já está escrito (férias, atestado) fica.
func (t *Template) setStatus(k *calculator, m *monthSheet, r *row, date time.Time, worked bool) {
	if k.statusOf(m, r) != "" {
		return
	}
	status := statusWorkday
	if wd := date.Weekday(); wd == time.Saturday || wd == time.Sunday {
		status = statusWeekend
	} else if name := nationalHoliday(date); name != "" && !worked {
		status = statusHoliday
		t.w.setText(r.ensure(m.cols.note), "Feriado nacional "+name+".")
	}
	t.w.setText(r.ensure(m.cols.status), status)
}

func (t *Template) write(m *monthSheet, r *row, x Row) {
	put := func(in, out, total int, i *Interval) {
		if i == nil {
			resetTime(r.cell(in))
			resetTime(r.cell(out))
			return
		}
		r.ensure(in).setNumber(float64(i.Start) / (24 * 60))
		r.ensure(out).setNumber(float64(i.End%(24*60)) / (24 * 60))
		// Saída depois da meia-noite: a conta precisa do MOD, como nas linhas
		// de turno noturno do modelo. Sem ele o total sai negativo.
		if f := r.ensure(total); i.End >= 24*60 && f.f != nil && !strings.Contains(strings.ToUpper(f.f.text), "MOD(") {
			f.f.text = fmt.Sprintf("MOD(%s%d-%s%d,1)", colName(out), r.num, colName(in), r.num)
		}
	}
	put(m.cols.morningIn, m.cols.morningOut, m.cols.morningTotal, x.Morning)
	put(m.cols.noonIn, m.cols.noonOut, m.cols.noonTotal, x.Afternoon)
	if x.Project == "" {
		resetText(r.cell(m.cols.project))
	} else {
		t.w.setText(r.ensure(m.cols.project), x.Project)
	}
	if x.Note == "" {
		resetText(r.cell(m.cols.note))
		return
	}
	t.w.setText(r.ensure(m.cols.note), x.Note)
	if utf8.RuneCountInString(x.Note) > noteLine {
		r.minHeight(noteHeight)
	}
}

const (
	// noteLine é o que cabe numa linha da coluna Observação; com mais texto, a
	// linha fica com a altura das linhas preenchidas do modelo.
	noteLine   = 40
	noteHeight = 30
)

// minHeight aumenta a altura da linha até h pontos.
func (r *row) minHeight(h float64) {
	set := func(name, value string) {
		for i, a := range r.attrs {
			if a.Name.Space == "" && a.Name.Local == name {
				r.attrs[i].Value = value
				return
			}
		}
		r.attrs = append(r.attrs, xml.Attr{Name: xml.Name{Local: name}, Value: value})
	}
	for _, a := range r.attrs {
		if n, ok := parseNumber(a.Value); ok && a.Name.Space == "" && a.Name.Local == "ht" && n >= h {
			return
		}
	}
	set("ht", strconv.FormatFloat(h, 'g', -1, 64))
	set("customHeight", "1")
}

// resetTime esvazia um horário. O 00:00 que já vem no modelo fica.
func resetTime(c *cell) {
	if c == nil {
		return
	}
	if n, ok := parseNumber(c.v); ok && n == 0 && c.typ == "" && c.f == nil {
		return
	}
	c.clear()
}

func resetText(c *cell) {
	if c != nil {
		c.clear()
	}
}

// formulaColumns são as colunas calculadas da tabela.
func (m *monthSheet) formulaColumns() []int {
	cols := []int{m.cols.morningTotal, m.cols.noonTotal, m.cols.total}
	if m.cols.exitDate > 0 {
		cols = append(cols, m.cols.exitDate)
	}
	return cols
}

// patterns acha a fórmula mais comum de cada coluna calculada, com o número da
// linha trocado por 1.
func (m *monthSheet) patterns() map[int]string {
	out := map[int]string{}
	for _, col := range m.formulaColumns() {
		count := map[string]int{}
		for n := m.first; n <= m.last; n++ {
			c := m.row(n).cell(col)
			if c == nil || c.f == nil || !onlyRow(c.f.text, n) {
				continue
			}
			p := translate(c.f.text, 1-n, 0)
			count[p]++
			if best := out[col]; best == "" || count[p] > count[best] || count[p] == count[best] && p < best {
				out[col] = p
			}
		}
	}
	return out
}

// onlyRow diz se todas as referências da fórmula são da linha n.
func onlyRow(f string, n int) bool {
	for _, t := range tokenize(f) {
		if t.kind == tokRef && (t.a.row != n || t.b.row != n || t.sheet != "") {
			return false
		}
	}
	return true
}

// repair põe a fórmula padrão da coluna onde ela aponta para outra linha (o que
// soma horas do dia vizinho) e, nas linhas que vão receber horas, onde ela
// falta (o que deixa horas fora do total).
func (m *monthSheet) repair(r *row, patterns map[int]string, filled bool) {
	for _, col := range m.formulaColumns() {
		p, ok := patterns[col]
		if !ok {
			continue
		}
		c := r.cell(col)
		missing := c == nil || c.f == nil
		if missing && filled || !missing && !onlyRow(c.f.text, r.num) {
			c = r.ensure(col)
			c.clear()
			c.f = &formula{text: translate(p, r.num-1, 0)}
		}
	}
}

var (
	reTailSqref   = regexp.MustCompile(`(\b(?:sqref|ref)=")([^"]*)(")`)
	reTailXMSqref = regexp.MustCompile(`(<xm:sqref>)([^<]*)(</xm:sqref>)`)
	reTailFormula = regexp.MustCompile(`(<(?:formula|formula1|formula2|xm:f)(?: [^>]*)?>)([^<]*)(</)`)
	reDimension   = regexp.MustCompile(`(<dimension ref=")([^"]*)(")`)
	reDefinedName = regexp.MustCompile(`(<definedName\b[^>]*>)([^<]*)(</definedName>)`)
)

// replaceGroup troca o segundo grupo de cada achado.
func replaceGroup(re *regexp.Regexp, s string, fn func(string) string) string {
	return re.ReplaceAllStringFunc(s, func(m string) string {
		g := re.FindStringSubmatch(m)
		return g[1] + fn(g[2]) + g[3]
	})
}

// insertRow copia a linha after logo abaixo dela, sem horas nem textos, e
// empurra o resto da aba. Tudo o que aponta para a aba acompanha.
func (t *Template) insertRow(m *monthSheet, after int) {
	src := m.row(after)
	fresh := &row{num: after, attrs: slices.Clone(src.attrs)}
	for _, c := range src.cells {
		n := &cell{col: c.col, attrs: slices.Clone(c.attrs), typ: c.typ, v: c.v, hasV: c.hasV, inline: c.inline}
		if c.f != nil {
			n.f = &formula{attrs: slices.Clone(c.f.attrs), text: translate(c.f.text, 1, 0)}
		}
		fresh.cells = append(fresh.cells, n)
	}
	for _, c := range []int{
		m.cols.status, m.cols.morningIn, m.cols.morningOut, m.cols.noonIn, m.cols.noonOut, m.cols.project, m.cols.note,
	} {
		if x := fresh.cell(c); x != nil {
			x.clear()
		}
	}

	shiftAttr := func(s string) string {
		areas := strings.Fields(s)
		for i, a := range areas {
			areas[i] = shiftFormula(a, m.name, m.name, after)
		}
		return strings.Join(areas, " ")
	}
	for _, sh := range t.w.sheets {
		shift := func(s string) string { return shiftFormula(s, sh.name, m.name, after) }
		for _, r := range sh.rows {
			for _, c := range r.cells {
				if c.f == nil {
					continue
				}
				if s := shift(c.f.text); s != c.f.text {
					c.f.text = s
					sh.changed = true
				}
			}
		}
		tail := replaceGroup(reTailFormula, sh.tail, func(raw string) string {
			before := unescaper.Replace(raw)
			if f := shift(before); f != before {
				return escapeText(f)
			}
			return raw
		})
		if tail != sh.tail {
			sh.tail = tail
			sh.changed = true
		}
	}
	m.head = replaceGroup(reDimension, m.head, shiftAttr)
	m.tail = replaceGroup(reTailSqref, m.tail, shiftAttr)
	m.tail = replaceGroup(reTailXMSqref, m.tail, shiftAttr)
	book := string(t.w.parts[workbookPart])
	t.w.setPart(workbookPart, []byte(replaceGroup(reDefinedName, book, func(s string) string {
		return escapeText(shiftFormula(unescaper.Replace(s), "", m.name, after))
	})))

	at := 0
	for i, r := range m.rows {
		if r.num > after {
			r.num++
		} else {
			at = i + 1
		}
	}
	fresh.num = after + 1
	m.rows = slices.Insert(m.rows, at, fresh)
	m.last++
}

func (s *sheet) ensureRow(num int) *row {
	i, ok := slices.BinarySearchFunc(s.rows, num, func(r *row, n int) int { return r.num - n })
	if !ok {
		s.rows = slices.Insert(s.rows, i, &row{num: num})
	}
	return s.rows[i]
}
