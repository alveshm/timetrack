package spreadsheet

import "time"

// nationalHoliday devolve o feriado nacional do dia, no formato que completa
// "Feriado nacional ...", ou vazio. Pontos facultativos (Carnaval, Corpus
// Christi) e feriados estaduais e municipais ficam de fora.
func nationalHoliday(d time.Time) string {
	switch [2]int{int(d.Month()), d.Day()} {
	case [2]int{1, 1}:
		return "da Confraternização Universal"
	case [2]int{4, 21}:
		return "de Tiradentes"
	case [2]int{5, 1}:
		return "do Dia do Trabalho"
	case [2]int{9, 7}:
		return "da Independência do Brasil"
	case [2]int{10, 12}:
		return "de Nossa Senhora Aparecida"
	case [2]int{11, 2}:
		return "de Finados"
	case [2]int{11, 15}:
		return "da Proclamação da República"
	case [2]int{11, 20}:
		return "da Consciência Negra"
	case [2]int{12, 25}:
		return "de Natal"
	}
	goodFriday := easter(d.Year()).AddDate(0, 0, -2)
	if d.Month() == goodFriday.Month() && d.Day() == goodFriday.Day() {
		return "da Paixão de Cristo"
	}
	return ""
}

// easter calcula o domingo de Páscoa (algoritmo de Meeus, calendário gregoriano).
func easter(year int) time.Time {
	a, b, c := year%19, year/100, year%100
	d, e := b/4, b%4
	g := (8*b + 13) / 25
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	n := h + l - 7*m + 114
	return time.Date(year, time.Month(n/31), n%31+1, 0, 0, 0, 0, time.UTC)
}
