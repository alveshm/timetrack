package spreadsheet

import (
	"slices"
	"strings"
	"time"
)

// Entry é um lançamento do sistema já ligado a um projeto da planilha.
type Entry struct {
	Start, End time.Time
	Project    string // nome na planilha; vazio se ainda não foi escolhido
	Text       string // o que vai para a coluna Observação e Atividades
}

const (
	day  = 24 * 60
	noon = 12 * 60
	// Um período que começa de manhã e termina até as 13:00 cabe inteiro na
	// manhã. Passou disso, é dividido ao meio-dia entre manhã e tarde.
	lunchLimit = 13 * 60
	evening    = 18 * 60
)

// span é um período sem intervalo, de um projeto só.
type span struct {
	start, end int // minutos desde a meia-noite do dia em que começou
	date       time.Time
	project    string
	items      []item
}

type item struct {
	start, end int
	text       string
}

// BuildRows monta as linhas da planilha a partir dos lançamentos, por mês e dia
// do mês. Lançamentos encostados do mesmo projeto viram um período só; cada
// linha tem um projeto, um período de manhã e um de tarde. O que não couber na
// linha (outra pausa, turno da noite, outro projeto) vai para outra linha do
// mesmo dia. O turno que passa da meia-noite fica no dia em que começou.
//
// first é o começo do primeiro mês do modelo: o que vem antes é cortado.
func BuildRows(entries []Entry, loc *time.Location, first time.Time) map[Month]map[int][]Row {
	entries = slices.Clone(entries)
	slices.SortStableFunc(entries, func(a, b Entry) int { return a.Start.Compare(b.Start) })

	var spans []span
	var lastEnd time.Time
	for _, e := range entries {
		// A planilha é em hh:mm, e o timer grava segundos.
		start, end := e.Start.Round(time.Minute).In(loc), e.End.Round(time.Minute).In(loc)
		if start.Before(first) {
			start = first.In(loc)
		}
		if !end.After(start) {
			continue
		}
		size := int(end.Sub(start) / time.Minute)
		if n := len(spans); n > 0 && lastEnd.Equal(start) && spans[n-1].project == e.Project &&
			spans[n-1].end-spans[n-1].start+size < day {
			s := &spans[n-1]
			s.items = append(s.items, item{s.end, s.end + size, e.Text})
			s.end += size
			lastEnd = end
			continue
		}
		at := start.Hour()*60 + start.Minute()
		spans = append(spans, span{
			start: at, end: at + size, date: start, project: e.Project,
			items: []item{{at, at + size, e.Text}},
		})
		lastEnd = end
	}

	out := map[Month]map[int][]Row{}
	for i := 0; i < len(spans); {
		j := i
		for j < len(spans) && sameDay(spans[i].date, spans[j].date) {
			j++
		}
		month := MonthOf(spans[i].date)
		if out[month] == nil {
			out[month] = map[int][]Row{}
		}
		out[month][spans[i].date.Day()] = dayRows(spans[i:j])
		i = j
	}
	return out
}

func sameDay(a, b time.Time) bool {
	return a.Year() == b.Year() && a.YearDay() == b.YearDay()
}

func dayRows(spans []span) []Row {
	type block struct {
		project         string
		morning, others []span
	}
	var blocks []*block
	for _, s := range spans {
		i := slices.IndexFunc(blocks, func(b *block) bool { return b.project == s.project })
		if i < 0 {
			i = len(blocks)
			blocks = append(blocks, &block{project: s.project})
		}
		b := blocks[i]
		switch {
		case s.start >= noon:
			b.others = append(b.others, s)
		case s.end <= lunchLimit:
			b.morning = append(b.morning, s)
		default:
			morning, rest := s, s
			morning.end, rest.start = noon, noon
			b.morning = append(b.morning, morning)
			b.others = append(b.others, rest)
		}
	}
	var out []Row
	for _, b := range blocks {
		for i := range max(len(b.morning), len(b.others)) {
			r := Row{Project: b.project}
			var parts []span
			if i < len(b.morning) {
				r.Morning = &Interval{b.morning[i].start, b.morning[i].end}
				parts = append(parts, b.morning[i])
			}
			if i < len(b.others) {
				r.Afternoon = &Interval{b.others[i].start, b.others[i].end}
				parts = append(parts, b.others[i])
			}
			r.Note = note(parts)
			out = append(out, r)
		}
	}
	return out
}

// maxNote fica abaixo do limite de uma célula do Excel (32767 caracteres).
const maxNote = 32000

// note escreve "Manhã: a; b. Tarde: c." como nas linhas preenchidas do modelo.
// Uma linha só com turno da noite não leva o nome do período.
func note(parts []span) string {
	var out []string
	for _, s := range parts {
		var texts []string
		for _, it := range s.items {
			if it.end <= s.start || it.start >= s.end {
				continue
			}
			text := strings.TrimRight(strings.TrimSpace(it.text), ".;")
			if text != "" && !slices.Contains(texts, text) {
				texts = append(texts, text)
			}
		}
		if len(texts) == 0 {
			continue
		}
		label := "Manhã: "
		if s.start >= evening {
			label = "Noite: "
			if len(parts) == 1 {
				label = ""
			}
		} else if s.start >= noon {
			label = "Tarde: "
		}
		out = append(out, label+strings.Join(texts, "; ")+".")
	}
	text := []rune(strings.Join(out, " "))
	if len(text) > maxNote {
		text = append(text[:maxNote], '…')
	}
	return string(text)
}
