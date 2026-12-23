package spreadsheet

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// cellRef é uma referência como $B$12; absRow e absCol marcam o cifrão.
type cellRef struct {
	col, row       int
	absCol, absRow bool
}

func (r cellRef) String() string {
	var b strings.Builder
	if r.absCol {
		b.WriteByte('$')
	}
	b.WriteString(colName(r.col))
	if r.absRow {
		b.WriteByte('$')
	}
	b.WriteString(strconv.Itoa(r.row))
	return b.String()
}

func colName(n int) string {
	var s []byte
	for ; n > 0; n = (n - 1) / 26 {
		s = append([]byte{byte('A' + (n-1)%26)}, s...)
	}
	return string(s)
}

// scanCellRef lê uma referência no começo de s e devolve o tamanho lido.
func scanCellRef(s string) (cellRef, int, bool) {
	var r cellRef
	i := 0
	if i < len(s) && s[i] == '$' {
		r.absCol = true
		i++
	}
	start := i
	for i < len(s) && i-start < 4 && (s[i] >= 'A' && s[i] <= 'Z' || s[i] >= 'a' && s[i] <= 'z') {
		r.col = r.col*26 + int(s[i]&^0x20-'A') + 1
		i++
	}
	if n := i - start; n == 0 || n > 3 {
		return cellRef{}, 0, false
	}
	if i < len(s) && s[i] == '$' {
		r.absRow = true
		i++
	}
	start = i
	for i < len(s) && i-start < 8 && s[i] >= '0' && s[i] <= '9' {
		r.row = r.row*10 + int(s[i]-'0')
		i++
	}
	if n := i - start; n == 0 || n > 7 || r.row == 0 {
		return cellRef{}, 0, false
	}
	return r, i, true
}

func parseCellRef(s string) (cellRef, bool) {
	r, n, ok := scanCellRef(s)
	return r, ok && n == len(s)
}

type tokenKind int

const (
	tokOther  tokenKind = iota // operadores e pontuação
	tokNumber                  // 1, 0.5
	tokString                  // "texto", já sem as aspas
	tokName                    // função, TRUE, nome definido
	tokRef                     // A1, $M$9:$M$62, AGOSTO!L41
)

// token é um pedaço da fórmula. from e to são as posições no texto original.
type token struct {
	kind     tokenKind
	text     string
	from, to int
	// Só em tokRef. sheet é vazio quando a referência não diz a aba; refFrom é
	// onde começa a parte depois do "!".
	sheet   string
	refFrom int
	a, b    cellRef
	isRange bool
}

func isNameRune(r rune) bool {
	return r == '_' || r == '.' || r == '\\' || unicode.IsLetter(r) || unicode.IsDigit(r)
}

// tokenize separa uma fórmula. Não valida a sintaxe: o que não reconhece vira
// tokOther, um caractere por vez.
func tokenize(s string) []token {
	var out []token
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\n' || c == '\r' || c == '\t':
			i++
		case c == '"':
			text, n := scanQuoted(s[i:], '"')
			out = append(out, token{kind: tokString, text: text, from: i, to: i + n})
			i += n
		case c == '\'':
			sheet, n := scanQuoted(s[i:], '\'')
			if i+n < len(s) && s[i+n] == '!' {
				t := scanRefToken(s, i, i+n+1, sheet)
				out = append(out, t)
				i = t.to
				continue
			}
			out = append(out, token{text: s[i : i+n], from: i, to: i + n})
			i += n
		case c >= '0' && c <= '9' || c == '.':
			n := scanNumber(s[i:])
			out = append(out, token{kind: tokNumber, text: s[i : i+n], from: i, to: i + n})
			i += n
		default:
			if t := scanRefToken(s, i, i, ""); t.kind == tokRef {
				out = append(out, t)
				i = t.to
				continue
			}
			n := 0
			for n < len(s)-i {
				r, size := utf8.DecodeRuneInString(s[i+n:])
				if !isNameRune(r) {
					break
				}
				n += size
			}
			if n == 0 {
				_, n = utf8.DecodeRuneInString(s[i:])
				// Operadores de dois caracteres.
				if i+2 <= len(s) && (s[i:i+2] == "<>" || s[i:i+2] == "<=" || s[i:i+2] == ">=") {
					n = 2
				}
				out = append(out, token{text: s[i : i+n], from: i, to: i + n})
				i += n
				continue
			}
			if i+n < len(s) && s[i+n] == '!' {
				t := scanRefToken(s, i, i+n+1, s[i:i+n])
				out = append(out, t)
				i = t.to
				continue
			}
			out = append(out, token{kind: tokName, text: s[i : i+n], from: i, to: i + n})
			i += n
		}
	}
	return out
}

// scanRefToken lê A1 ou A1:B2 a partir de at. Se não houver referência ali,
// devolve um tokOther que vai até at (ou um caractere, se at == from).
func scanRefToken(s string, from, at int, sheet string) token {
	miss := token{text: s[from:max(at, min(from+1, len(s)))], from: from, to: max(at, min(from+1, len(s)))}
	a, n, ok := scanCellRef(s[at:])
	if !ok || !endsRef(s[at+n:]) {
		return miss
	}
	t := token{kind: tokRef, from: from, to: at + n, sheet: sheet, refFrom: at, a: a, b: a}
	if t.to < len(s) && s[t.to] == ':' {
		if b, m, ok := scanCellRef(s[t.to+1:]); ok && endsRef(s[t.to+1+m:]) {
			t.b, t.isRange = b, true
			t.to += 1 + m
		}
	}
	t.text = s[from:t.to]
	return t
}

// endsRef evita ler LOG10( ou A1B como referência.
func endsRef(rest string) bool {
	if rest == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return !isNameRune(r) && r != '(' && r != '!'
}

func scanQuoted(s string, q byte) (text string, n int) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		if s[i] != q {
			b.WriteByte(s[i])
			continue
		}
		if i+1 < len(s) && s[i+1] == q {
			b.WriteByte(q)
			i++
			continue
		}
		return b.String(), i + 1
	}
	return b.String(), len(s)
}

func scanNumber(s string) int {
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
		i++
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		j := i + 1
		if j < len(s) && (s[j] == '+' || s[j] == '-') {
			j++
		}
		if j < len(s) && s[j] >= '0' && s[j] <= '9' {
			for i = j; i < len(s) && s[i] >= '0' && s[i] <= '9'; i++ {
			}
		}
	}
	return max(i, 1)
}

// mapRefs reescreve as referências da fórmula com fn, que recebe a referência
// inteira e devolve os novos cantos.
func mapRefs(s string, fn func(t token) (cellRef, cellRef)) string {
	var b strings.Builder
	last := 0
	for _, t := range tokenize(s) {
		if t.kind != tokRef {
			continue
		}
		a, z := fn(t)
		b.WriteString(s[last:t.refFrom])
		b.WriteString(a.String())
		if t.isRange {
			b.WriteString(":" + z.String())
		}
		last = t.to
	}
	b.WriteString(s[last:])
	return b.String()
}

// translate copia a fórmula para outra célula, como o copiar e colar do Excel:
// só as partes sem cifrão andam.
func translate(s string, rows, cols int) string {
	move := func(r cellRef) cellRef {
		if !r.absRow {
			r.row += rows
		}
		if !r.absCol {
			r.col += cols
		}
		return r
	}
	return mapRefs(s, func(t token) (cellRef, cellRef) { return move(t.a), move(t.b) })
}

// shiftFormula ajusta a fórmula de uma célula da aba own quando uma linha entra
// logo depois da linha after da aba target.
func shiftFormula(s, own, target string, after int) string {
	return mapRefs(s, func(t token) (cellRef, cellRef) {
		sheet := t.sheet
		if sheet == "" {
			sheet = own
		}
		if !strings.EqualFold(sheet, target) {
			return t.a, t.b
		}
		return shiftArea(t.a, t.b, after)
	})
}

// shiftArea empurra a área para baixo. Um intervalo de várias linhas que passa
// por after, ou termina nela, cresce e inclui a linha nova: é o que mantém os
// totais somando o mês inteiro quando a linha entra depois do último dia.
func shiftArea(a, b cellRef, after int) (cellRef, cellRef) {
	multi := a.row < b.row
	if a.row > after {
		a.row++
	}
	if b.row > after || multi && b.row == after {
		b.row++
	}
	return a, b
}
