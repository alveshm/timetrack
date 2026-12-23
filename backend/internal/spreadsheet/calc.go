package spreadsheet

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Este arquivo calcula as fórmulas do modelo, para o arquivo gerado já sair com
// os valores certos gravados. Cobre as funções que o modelo usa; fórmula com
// outra função fica com o valor que tinha e o Excel a refaz ao abrir.

var errUnsupported = errors.New("fórmula não suportada")

type valueKind int

const (
	kindEmpty valueKind = iota
	kindNumber
	kindText
	kindBool
	kindError
)

type value struct {
	kind valueKind
	n    float64 // kindNumber; kindBool usa 0 e 1
	s    string  // kindText e kindError
}

func number(n float64) value { return value{kind: kindNumber, n: n} }
func text(s string) value    { return value{kind: kindText, s: s} }
func xlError(s string) value { return value{kind: kindError, s: s} }
func boolean(b bool) value {
	if b {
		return value{kind: kindBool, n: 1}
	}
	return value{kind: kindBool}
}

// num converte para número como o Excel faz numa conta.
func (v value) num() (float64, bool) {
	switch v.kind {
	case kindEmpty:
		return 0, true
	case kindNumber, kindBool:
		return v.n, true
	case kindText:
		n, err := strconv.ParseFloat(strings.TrimSpace(v.s), 64)
		return n, err == nil
	}
	return 0, false
}

func (v value) str() string {
	switch v.kind {
	case kindNumber:
		return strconv.FormatFloat(v.n, 'g', -1, 64)
	case kindBool:
		if v.n != 0 {
			return "TRUE"
		}
		return "FALSE"
	}
	return v.s
}

type cellKey struct {
	sheet    *sheet
	row, col int
}

// Limites do cálculo. O modelo real usa uma fração deles; servem para um
// arquivo montado de propósito não prender nem derrubar a API.
const (
	maxFormula = 8192       // o limite do próprio Excel, em caracteres
	maxDepth   = 10_000     // expressões abertas ao mesmo tempo, somando as células encadeadas
	maxSteps   = 50_000_000 // linhas e células visitadas por áreas como em SUM
)

type calculator struct {
	w    *workbook
	memo map[cellKey]value
	// failed são as fórmulas que ficam para o Excel calcular.
	failed map[cellKey]bool
	busy   map[cellKey]bool
	depth  int
	steps  int
}

func newCalculator(w *workbook) *calculator {
	return &calculator{w: w, memo: map[cellKey]value{}, failed: map[cellKey]bool{}, busy: map[cellKey]bool{}}
}

// enter abre um nível do cálculo (uma célula ou um parêntese) e diz se cabe;
// se couber, leave fecha.
func (k *calculator) enter() bool {
	if k.depth == maxDepth {
		return false
	}
	k.depth++
	return true
}

func (k *calculator) leave() { k.depth-- }

func (k *calculator) literal(c *cell) value {
	switch c.typ {
	case "s":
		if i, err := strconv.Atoi(c.v); err == nil && i >= 0 && i < len(k.w.strings) {
			return text(k.w.strings[i])
		}
		return value{}
	case "str":
		return text(c.v)
	case "inlineStr":
		return text(c.inline)
	case "b":
		return boolean(c.v == "1")
	case "e":
		return xlError(c.v)
	}
	if n, err := strconv.ParseFloat(c.v, 64); err == nil {
		return number(n)
	}
	return value{}
}

// cell devolve o valor da célula, calculando a fórmula se houver.
func (k *calculator) cell(sh *sheet, rowNum, col int) (value, error) {
	c := sh.row(rowNum).cell(col)
	if c == nil {
		return value{}, nil
	}
	if c.f == nil || c.f.isArray() {
		return k.literal(c), nil
	}
	key := cellKey{sh, rowNum, col}
	if v, ok := k.memo[key]; ok {
		return v, nil
	}
	if k.busy[key] || k.failed[key] { // busy: referência circular
		return value{}, errUnsupported
	}
	if !k.enter() {
		return value{}, errUnsupported
	}
	defer k.leave()
	k.busy[key] = true
	defer delete(k.busy, key)
	v, err := k.formula(sh, c.f.text)
	if err != nil {
		k.failed[key] = true
		return value{}, err
	}
	k.memo[key] = v
	return v, nil
}

func (k *calculator) formula(sh *sheet, src string) (value, error) {
	if utf8.RuneCountInString(src) > maxFormula {
		return value{}, errUnsupported
	}
	p := &parser{k: k, sheet: sh, toks: tokenize(src)}
	n, err := p.expr(0)
	if err != nil {
		return value{}, err
	}
	if p.pos != len(p.toks) {
		return value{}, errUnsupported
	}
	v, err := n.scalar(k)
	if err == nil && v.kind == kindEmpty {
		v = number(0) // =A1 de célula vazia mostra 0
	}
	return v, err
}

// node é o resultado de uma subexpressão: um valor ou uma área.
type node struct {
	v     value
	area  bool
	sheet *sheet
	a, b  cellRef
}

func (n node) scalar(k *calculator) (value, error) {
	if !n.area {
		return n.v, nil
	}
	if n.a.row != n.b.row || n.a.col != n.b.col {
		return value{}, errUnsupported
	}
	return k.cell(n.sheet, n.a.row, n.a.col)
}

// each percorre os valores da área, linha a linha.
func (n node) each(k *calculator, fn func(row, col int, v value) error) error {
	for _, r := range n.sheet.rows {
		if k.steps++; k.steps > maxSteps {
			return errUnsupported
		}
		if r.num < n.a.row || r.num > n.b.row {
			continue
		}
		for _, c := range r.cells {
			if k.steps++; k.steps > maxSteps {
				return errUnsupported
			}
			if c.col < n.a.col || c.col > n.b.col {
				continue
			}
			v, err := k.cell(n.sheet, r.num, c.col)
			if err != nil {
				return err
			}
			if err := fn(r.num, c.col, v); err != nil {
				return err
			}
		}
	}
	return nil
}

type parser struct {
	k     *calculator
	sheet *sheet
	toks  []token
	pos   int
}

func (p *parser) peek() string {
	if p.pos < len(p.toks) && p.toks[p.pos].kind == tokOther {
		return p.toks[p.pos].text
	}
	return ""
}

func (p *parser) accept(op string) bool {
	if p.peek() == op {
		p.pos++
		return true
	}
	return false
}

var precedence = map[string]int{
	"=": 1, "<>": 1, "<": 1, ">": 1, "<=": 1, ">=": 1,
	"&": 2, "+": 3, "-": 3, "*": 4, "/": 4, "^": 5,
}

func (p *parser) expr(minPrec int) (node, error) {
	left, err := p.unary()
	if err != nil {
		return node{}, err
	}
	for {
		op := p.peek()
		prec := precedence[op]
		if prec == 0 || prec <= minPrec {
			return left, nil
		}
		p.pos++
		right, err := p.expr(prec)
		if err != nil {
			return node{}, err
		}
		a, err := left.scalar(p.k)
		if err != nil {
			return node{}, err
		}
		b, err := right.scalar(p.k)
		if err != nil {
			return node{}, err
		}
		left = node{v: binary(op, a, b)}
	}
}

func (p *parser) unary() (node, error) {
	if !p.k.enter() {
		return node{}, errUnsupported
	}
	defer p.k.leave()
	switch {
	case p.accept("-"):
		n, err := p.unary()
		if err != nil {
			return node{}, err
		}
		v, err := n.scalar(p.k)
		if err != nil {
			return node{}, err
		}
		return node{v: binary("-", number(0), v)}, nil
	case p.accept("+"):
		return p.unary()
	}
	return p.primary()
}

func (p *parser) primary() (node, error) {
	if p.pos >= len(p.toks) {
		return node{}, errUnsupported
	}
	t := p.toks[p.pos]
	p.pos++
	switch t.kind {
	case tokNumber:
		n, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return node{}, errUnsupported
		}
		return node{v: number(n)}, nil
	case tokString:
		return node{v: text(t.text)}, nil
	case tokRef:
		sh := p.sheet
		if t.sheet != "" {
			if sh = p.k.w.sheet(t.sheet); sh == nil {
				return node{}, errUnsupported
			}
		}
		return node{area: true, sheet: sh, a: t.a, b: t.b}, nil
	case tokName:
		name := strings.ToUpper(t.text)
		if !p.accept("(") {
			switch name {
			case "TRUE":
				return node{v: boolean(true)}, nil
			case "FALSE":
				return node{v: boolean(false)}, nil
			}
			return node{}, errUnsupported
		}
		var args []node
		for !p.accept(")") {
			if len(args) > 0 && !p.accept(",") {
				return node{}, errUnsupported
			}
			a, err := p.expr(0)
			if err != nil {
				return node{}, err
			}
			args = append(args, a)
		}
		v, err := p.k.call(name, args)
		return node{v: v}, err
	}
	if t.text == "(" {
		n, err := p.expr(0)
		if err != nil {
			return node{}, err
		}
		if !p.accept(")") {
			return node{}, errUnsupported
		}
		return n, nil
	}
	return node{}, errUnsupported
}

func binary(op string, a, b value) value {
	for _, v := range []value{a, b} {
		if v.kind == kindError {
			return v
		}
	}
	switch op {
	case "&":
		return text(a.str() + b.str())
	case "=", "<>", "<", ">", "<=", ">=":
		c := compare(a, b)
		switch op {
		case "=":
			return boolean(c == 0)
		case "<>":
			return boolean(c != 0)
		case "<":
			return boolean(c < 0)
		case ">":
			return boolean(c > 0)
		case "<=":
			return boolean(c <= 0)
		}
		return boolean(c >= 0)
	}
	x, ok1 := a.num()
	y, ok2 := b.num()
	if !ok1 || !ok2 {
		return xlError("#VALUE!")
	}
	switch op {
	case "+":
		return number(x + y)
	case "-":
		return number(x - y)
	case "*":
		return number(x * y)
	case "/":
		if y == 0 {
			return xlError("#DIV/0!")
		}
		return number(x / y)
	}
	return number(math.Pow(x, y))
}

// compare segue a ordem do Excel: número < texto < lógico, texto sem
// diferenciar maiúsculas, e célula vazia igual a 0 e a "".
func compare(a, b value) int {
	fill := func(v, other value) value {
		if v.kind != kindEmpty {
			return v
		}
		switch other.kind {
		case kindText:
			return text("")
		case kindBool:
			return boolean(false)
		}
		return number(0)
	}
	a, b = fill(a, b), fill(b, a)
	if a.kind != b.kind {
		return int(a.kind) - int(b.kind)
	}
	if a.kind == kindText {
		return strings.Compare(strings.ToLower(a.s), strings.ToLower(b.s))
	}
	switch {
	case a.n < b.n:
		return -1
	case a.n > b.n:
		return 1
	}
	return 0
}

func (k *calculator) call(name string, args []node) (value, error) {
	scalars := func(want int) ([]value, error) {
		if len(args) != want {
			return nil, errUnsupported
		}
		out := make([]value, want)
		for i, a := range args {
			v, err := a.scalar(k)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	}
	switch name {
	case "SUM":
		return k.sum(args)
	case "MOD":
		v, err := scalars(2)
		if err != nil {
			return value{}, err
		}
		for _, x := range v {
			if x.kind == kindError {
				return x, nil
			}
		}
		n, ok1 := v[0].num()
		d, ok2 := v[1].num()
		if !ok1 || !ok2 {
			return xlError("#VALUE!"), nil
		}
		if d == 0 {
			return xlError("#DIV/0!"), nil
		}
		return number(n - d*math.Floor(n/d)), nil
	case "IFERROR":
		v, err := scalars(2)
		if err != nil {
			return value{}, err
		}
		if v[0].kind == kindError {
			return v[1], nil
		}
		return v[0], nil
	case "IF":
		if len(args) < 2 || len(args) > 3 {
			return value{}, errUnsupported
		}
		cond, err := args[0].scalar(k)
		if err != nil || cond.kind == kindError {
			return cond, err
		}
		n, ok := cond.num()
		if !ok {
			return xlError("#VALUE!"), nil
		}
		if n != 0 {
			return args[1].scalar(k)
		}
		if len(args) == 2 {
			return boolean(false), nil
		}
		return args[2].scalar(k)
	case "OR", "AND":
		result := name == "AND"
		for _, a := range args {
			v, err := a.scalar(k)
			if err != nil || v.kind == kindError {
				return v, err
			}
			n, ok := v.num()
			if !ok {
				return xlError("#VALUE!"), nil
			}
			if name == "OR" {
				result = result || n != 0
			} else {
				result = result && n != 0
			}
		}
		return boolean(result), nil
	case "COUNTIF":
		if len(args) != 2 || !args[0].area {
			return value{}, errUnsupported
		}
		crit, err := args[1].scalar(k)
		if err != nil {
			return value{}, err
		}
		match, err := criterion(crit)
		if err != nil {
			return value{}, err
		}
		count := 0.0
		err = args[0].each(k, func(_, _ int, v value) error {
			if match(v) {
				count++
			}
			return nil
		})
		return number(count), err
	case "SUMIF":
		if len(args) != 3 || !args[0].area || !args[2].area {
			return value{}, errUnsupported
		}
		crit, err := args[1].scalar(k)
		if err != nil {
			return value{}, err
		}
		return k.sumIf(args[0], crit, args[2])
	}
	return value{}, errUnsupported
}

func (k *calculator) sum(args []node) (value, error) {
	total := 0.0
	for _, a := range args {
		if !a.area {
			if a.v.kind == kindError {
				return a.v, nil
			}
			n, ok := a.v.num()
			if !ok {
				return xlError("#VALUE!"), nil
			}
			total += n
			continue
		}
		var failed value
		err := a.each(k, func(_, _ int, v value) error {
			switch v.kind {
			case kindNumber:
				total += v.n
			case kindError:
				failed = v
			}
			return nil
		})
		if err != nil || failed.kind == kindError {
			return failed, err
		}
	}
	return number(total), nil
}

func (k *calculator) sumIf(where node, crit value, sum node) (value, error) {
	match, err := criterion(crit)
	if err != nil {
		return value{}, err
	}
	total := 0.0
	err = where.each(k, func(row, col int, v value) error {
		if !match(v) {
			return nil
		}
		x, err := k.cell(sum.sheet, sum.a.row+row-where.a.row, sum.a.col+col-where.a.col)
		if x.kind == kindNumber {
			total += x.n
		}
		return err
	})
	return number(total), err
}

// criterion entende os critérios de SUMIF e COUNTIF que o modelo usa: um valor
// igual, ou uma comparação com número como ">0". Curingas não são suportados.
func criterion(crit value) (func(value) bool, error) {
	if crit.kind == kindEmpty {
		crit = number(0)
	}
	if crit.kind != kindText {
		return func(v value) bool { return v.kind == crit.kind && compare(v, crit) == 0 }, nil
	}
	for _, op := range []string{"<>", ">=", "<=", ">", "<", "="} {
		rest, ok := strings.CutPrefix(crit.s, op)
		if !ok {
			continue
		}
		n, err := strconv.ParseFloat(rest, 64)
		if err != nil {
			return nil, errUnsupported
		}
		return func(v value) bool {
			if v.kind != kindNumber {
				return op == "<>"
			}
			return binary(op, v, number(n)).n != 0
		}, nil
	}
	if strings.ContainsAny(crit.s, "*?~") {
		return nil, errUnsupported
	}
	return func(v value) bool { return v.kind == kindText && strings.EqualFold(v.s, crit.s) }, nil
}

// recalculate regrava o valor de toda fórmula cujo resultado mudou.
func (k *calculator) recalculate() {
	for _, sh := range k.w.sheets {
		for _, r := range sh.rows {
			for _, c := range r.cells {
				if c.f == nil || c.f.isArray() {
					continue
				}
				v, err := k.cell(sh, r.num, c.col)
				if err != nil || c.hasV && same(k.literal(c), v) {
					continue
				}
				c.store(v)
				sh.changed = true
			}
		}
	}
}

func same(a, b value) bool {
	if a.kind != b.kind {
		return false
	}
	if a.kind == kindNumber {
		return math.Abs(a.n-b.n) <= 1e-9*max(1, math.Abs(a.n))
	}
	return a == b
}

// store grava o resultado de uma fórmula, sem mexer nela.
func (c *cell) store(v value) {
	c.hasV, c.inline = true, ""
	switch v.kind {
	case kindText:
		c.typ, c.v = "str", v.s
	case kindBool:
		c.typ, c.v = "b", strconv.Itoa(int(v.n))
	case kindError:
		c.typ, c.v = "e", v.s
	default:
		c.typ, c.v = "", strconv.FormatFloat(v.n, 'g', -1, 64)
	}
}
