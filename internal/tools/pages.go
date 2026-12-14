package tools

import "fmt"

// maxPage is the largest page that a tool reads. A larger page is out of
// range: it keeps the offset to Multica small.
const maxPage = 1_000_000

// Page holds the page fields of a structured output.
type Page struct {
	Number  int  `json:"pagina" jsonschema:"Número de la página que trae esta respuesta."`
	Total   int  `json:"total" jsonschema:"Cantidad total de elementos de la lista."`
	HasNext bool `json:"hay_pagina_siguiente" jsonschema:"true si hay una página siguiente."`
}

// pager is one page of a list of total elements.
type pager struct {
	number int // the page that the user asked for; 0 is 1
	total  int
}

// newPager returns the pager of the "pagina" parameter. No value, null and 0
// are page 1.
func newPager(number *int) pager {
	if number == nil || *number == 0 {
		return pager{number: 1}
	}
	return pager{number: *number}
}

// offset is the number of elements before the page. It is 0 out of range.
func (p pager) offset() int {
	if p.number < 1 || p.number > maxPage {
		return 0
	}
	return (p.number - 1) * maxItems
}

// last is the number of the last page. An empty list has one page.
func (p pager) last() int { return max(1, (p.total+maxItems-1)/maxItems) }

// inRange reports whether the page exists.
func (p pager) inRange() bool { return p.number >= 1 && p.number <= min(p.last(), maxPage) }

// bounds returns the slice bounds of the page in a list of p.total elements.
func (p pager) bounds() (lo, hi int) {
	if !p.inRange() {
		return 0, 0
	}
	lo = min(p.offset(), p.total)
	return lo, min(lo+maxItems, p.total)
}

// rest is the number of elements after a page that shows shown elements.
func (p pager) rest(shown int) int {
	if !p.inRange() {
		return 0
	}
	return max(0, p.total-p.offset()-shown)
}

// out returns the page fields after a page that shows shown elements.
func (p pager) out(shown int) Page {
	return Page{Number: p.number, Total: p.total, HasNext: p.rest(shown) > 0}
}

// title is the text after the first sentence: " Página N." after page 1.
func (p pager) title() string {
	if p.number > 1 && p.inRange() {
		return fmt.Sprintf(" Página %d.", p.number)
	}
	return ""
}

// more is the last line when other pages follow, or "". It is short, for voice.
func (p pager) more(shown int) string {
	if r := p.rest(shown); r > 0 {
		return fmt.Sprintf("\nHay %d más. Pedí la página %d.", r, p.number+1)
	}
	return ""
}

// outOfRange is the line for a page that does not exist.
func (p pager) outOfRange() string {
	switch {
	case p.number < 1:
		return fmt.Sprintf("No hay página %d. Las páginas empiezan en 1.", p.number)
	case p.total == 0:
		return fmt.Sprintf("No hay página %d. La lista está vacía.", p.number)
	case p.last() == 1:
		return fmt.Sprintf("No hay página %d. Hay una sola página.", p.number)
	default:
		return fmt.Sprintf("No hay página %d. La última es la %d.", p.number, p.last())
	}
}

// changed is the line for an empty page inside the range of the total: the
// list changed between the count and the page of Multica. It does not say a
// last page, because the total of that response says that the page exists.
func (p pager) changed() string {
	if p.number == 1 {
		return "La página 1 está vacía porque la lista cambió. Pedí la página 1 de nuevo."
	}
	return fmt.Sprintf("La página %d está vacía porque la lista cambió. Pedí la página 1.", p.number)
}
