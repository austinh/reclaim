package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

var catColors = [numCats]lipgloss.Color{
	CatWorktrees: "#E5C07B",
	CatGit:       "#D19A66",
	CatPackages:  "#61AFEF",
	CatBuild:     "#C678DD",
	CatCaches:    "#56B6C2",
	CatDevTools:  "#98C379",
	CatLogs:      "#ABB2BF",
	CatBranches:  "#BE5046",
	CatBig:       "#E06C75",
}

const (
	otherColor = lipgloss.Color("#5C6370")
	freeColor  = lipgloss.Color("#2F3542")
)

type slice struct {
	name  string
	bytes int64
	color lipgloss.Color
	cat   Category
	isCat bool
}

// slices splits the whole disk: each category's measured bytes, everything reclaim doesn't
// list, and free space. Categories are what the treemap can open.
func (m *model) slices() []slice {
	var sums [numCats]int64
	for _, it := range m.items {
		sums[it.Cat] += max(it.Size(), 0)
	}
	var out []slice
	var known int64
	for c := Category(0); c < numCats; c++ {
		if sums[c] > 0 {
			out = append(out, slice{catNames[c], sums[c], catColors[c], c, true})
			known += sums[c]
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].bytes > out[j].bytes })
	used := int64(m.total) - int64(m.free0)
	if rest := used - known; rest > 0 {
		out = append(out, slice{"Everything else", rest, otherColor, 0, false})
	}
	out = append(out, slice{"Free", int64(m.free0), freeColor, 0, false})
	return out
}

// brailleBit maps a dot at (column dx, row dy) of a 2×4 braille cell to its bit.
var brailleBit = [4][2]int{{0x01, 0x08}, {0x02, 0x10}, {0x04, 0x20}, {0x40, 0x80}}

// donut draws the slices as a ring of braille dots. A braille dot is half a cell wide and a
// quarter tall, so with 1:2 cells the dots are square and the ring comes out round.
// The selected slice pops out by two dots.
func donut(ss []slice, sel, rows int, center [2]string) []string {
	cols := rows * 2
	W, H := float64(cols*2), float64(rows*4)
	cx, cy := W/2, H/2
	ro := H/2 - 0.5
	ri := ro * 0.6
	var total float64
	for _, s := range ss {
		total += float64(s.bytes)
	}
	ends := make([]float64, len(ss))
	acc := 0.0
	for i, s := range ss {
		acc += float64(s.bytes) / total
		ends[i] = acc
	}
	at := func(f float64) int {
		for i, e := range ends {
			if f <= e {
				return i
			}
		}
		return len(ss) - 1
	}
	grid := make([][]string, rows)
	for r := 0; r < rows; r++ {
		grid[r] = make([]string, cols)
		for c := 0; c < cols; c++ {
			bits := 0
			hits := map[int]int{}
			for dy := 0; dy < 4; dy++ {
				for dx := 0; dx < 2; dx++ {
					px := float64(c*2+dx) + 0.5 - cx
					py := float64(r*4+dy) + 0.5 - cy
					d := math.Hypot(px, py)
					if d < ri {
						continue
					}
					a := math.Atan2(px, -py)
					if a < 0 {
						a += 2 * math.Pi
					}
					si := at(a / (2 * math.Pi))
					lim := ro - 2
					if si == sel {
						lim = ro
					}
					if d > lim {
						continue
					}
					bits |= brailleBit[dy][dx]
					hits[si]++
				}
			}
			if bits == 0 {
				grid[r][c] = " "
				continue
			}
			best, bn := 0, -1
			for si, n := range hits {
				if n > bn || (n == bn && si < best) {
					best, bn = si, n
				}
			}
			st := lipgloss.NewStyle().Foreground(ss[best].color)
			if best == sel {
				st = st.Bold(true)
			}
			grid[r][c] = st.Render(string(rune(0x2800 + bits)))
		}
	}
	hole := int(ri) - 2
	for k, txt := range center {
		r := rows/2 - 1 + k
		w := runewidth.StringWidth(txt)
		start := (cols - w) / 2
		if r < 0 || r >= rows || start < 0 || w > hole {
			continue
		}
		st := sBold
		if k == 1 {
			st = sDim
		}
		for i, ch := range []rune(txt) {
			if start+i < cols {
				grid[r][start+i] = st.Render(string(ch))
			}
		}
	}
	lines := make([]string, rows)
	for r := range grid {
		lines[r] = strings.Join(grid[r], "")
	}
	return lines
}

type rect struct{ x, y, w, h float64 }

func worstRatio(areas []float64, short float64) float64 {
	var s, mx, mn float64
	mn = math.Inf(1)
	for _, a := range areas {
		s += a
		mx, mn = math.Max(mx, a), math.Min(mn, a)
	}
	s2, w2 := s*s, short*short
	return math.Max(w2*mx/s2, s2/(w2*mn))
}

// squarify lays out descending values as rectangles that stay close to square
// (Bruls, Huizing, van Wijk 2000).
func squarify(vals []float64, r rect) []rect {
	out := make([]rect, len(vals))
	var total float64
	for _, v := range vals {
		total += v
	}
	if total <= 0 {
		return out
	}
	areas := make([]float64, len(vals))
	for i, v := range vals {
		areas[i] = v * r.w * r.h / total
	}
	for i := 0; i < len(areas); {
		short := math.Min(r.w, r.h)
		j := i + 1
		worst := worstRatio(areas[i:j], short)
		for j < len(areas) {
			if nw := worstRatio(areas[i:j+1], short); nw <= worst {
				worst, j = nw, j+1
				continue
			}
			break
		}
		var s float64
		for _, a := range areas[i:j] {
			s += a
		}
		if r.w >= r.h {
			cw := s / r.h
			y := r.y
			for k := i; k < j; k++ {
				hh := areas[k] / cw
				out[k] = rect{r.x, y, cw, hh}
				y += hh
			}
			r = rect{r.x + cw, r.y, r.w - cw, r.h}
		} else {
			rh := s / r.w
			x := r.x
			for k := i; k < j; k++ {
				ww := areas[k] / rh
				out[k] = rect{x, r.y, ww, rh}
				x += ww
			}
			r = rect{r.x, r.y + rh, r.w, r.h - rh}
		}
		i = j
	}
	return out
}

func shade(c lipgloss.Color, f float64) lipgloss.Color {
	v, err := strconv.ParseUint(strings.TrimPrefix(string(c), "#"), 16, 32)
	if err != nil {
		return c
	}
	r, g, b := float64(v>>16&0xff)*f, float64(v>>8&0xff)*f, float64(v&0xff)*f
	return lipgloss.Color(fmt.Sprintf("#%02X%02X%02X", int(r), int(g), int(b)))
}

type tileItem struct {
	label, size string
	bytes       int64
}

// treemap fills cols×rows cells with one rectangle per item, area proportional to bytes.
// Layout runs in square units (a cell is twice as tall as wide) so tiles don't look stretched.
func treemap(items []tileItem, base lipgloss.Color, cols, rows int) []string {
	vals := make([]float64, len(items))
	for i, it := range items {
		vals[i] = float64(it.bytes)
	}
	rs := squarify(vals, rect{0, 0, float64(cols), float64(rows * 2)})
	owner := make([][]int, rows)
	for r := range owner {
		owner[r] = make([]int, cols)
		for c := range owner[r] {
			owner[r][c] = -1
			x, y := float64(c)+0.5, (float64(r)+0.5)*2
			for i, t := range rs {
				if x >= t.x && x < t.x+t.w && y >= t.y && y < t.y+t.h {
					owner[r][c] = i
					break
				}
			}
		}
	}
	text := make([][]rune, rows)
	for r := range text {
		text[r] = []rune(strings.Repeat(" ", cols))
	}
	for i, t := range rs {
		c0, r0 := int(math.Ceil(t.x-0.5)), int(math.Ceil(t.y/2-0.5))
		c1, r1 := int(math.Ceil(t.x+t.w-0.5)), int(math.Ceil((t.y+t.h)/2-0.5))
		w, h := c1-c0, r1-r0
		if w < 4 || h < 1 || r0 >= rows {
			continue
		}
		put := func(row int, s string) {
			s = runewidth.Truncate(s, w-2, "…")
			for k, ch := range []rune(s) {
				if c0+1+k < cols && row < rows {
					text[row][c0+1+k] = ch
				}
			}
		}
		put(r0, items[i].label)
		if h >= 2 {
			put(r0+1, items[i].size)
		} else if runewidth.StringWidth(items[i].label)+runewidth.StringWidth(items[i].size)+3 < w {
			put(r0, items[i].label+"  "+items[i].size)
		}
	}
	shades := []float64{0.95, 0.72, 0.55, 0.82, 0.64}
	lines := make([]string, rows)
	for r := 0; r < rows; r++ {
		var b strings.Builder
		for c := 0; c < cols; {
			o := owner[r][c]
			e := c
			for e < cols && owner[r][e] == o {
				e++
			}
			seg := string(text[r][c:e])
			if o < 0 {
				b.WriteString(seg)
			} else {
				bg := shade(base, shades[o%len(shades)])
				fg := lipgloss.Color("#0F1117")
				if o%len(shades) == 2 || o%len(shades) == 4 {
					fg = lipgloss.Color("#F3F4F6")
				}
				b.WriteString(lipgloss.NewStyle().Background(bg).Foreground(fg).Render(seg))
			}
			c = e
		}
		lines[r] = b.String()
	}
	return lines
}

func (m *model) mapItems(c Category, cols, rows int) []tileItem {
	var its []*Item
	for _, it := range m.items {
		if it.Cat == c && it.Size() > 0 {
			its = append(its, it)
		}
	}
	sort.Slice(its, func(i, j int) bool { return its[i].Size() > its[j].Size() })
	var total int64
	for _, it := range its {
		total += it.Size()
	}
	// Keep tiles that get at least ~3 rows by 10 cols of the area; fold the tail into one tile.
	minShare := 30.0 / float64(max(1, cols*rows))
	var out []tileItem
	var rest int64
	restN := 0
	for _, it := range its {
		if float64(it.Size())/float64(max(1, total)) < minShare || len(out) >= 24 {
			rest += it.Size()
			restN++
			continue
		}
		out = append(out, tileItem{it.Title, human(it.Size()), it.Size()})
	}
	if rest > 0 {
		out = append(out, tileItem{fmt.Sprintf("%d smaller", restN), human(rest), rest})
	}
	return out
}

func (m *model) donutRows() int { return max(6, min(14, (m.h-10)/2)) }

// diskTop is the donut with its legend beside it. sel pops out one slice; -1 pops none.
func (m *model) diskTop(ss []slice, sel, rows int) []string {
	used := 1 - float64(m.free0)/float64(m.total)
	center := [2]string{fmt.Sprintf("%.0f%% used", used*100), human(int64(m.free0)) + " free"}
	if rows < 12 {
		center = [2]string{fmt.Sprintf("%.0f%%", used*100), "used"}
	}
	ring := donut(ss, sel, rows, center)
	var legend []string
	for i, s := range ss {
		pct := float64(s.bytes) / float64(m.total) * 100
		mark := "  "
		name := sText.Render(fit(s.name, 24))
		if i == sel {
			mark, name = sAccent.Render("❯ "), sBold.Render(fit(s.name, 24))
		}
		legend = append(legend, mark+lipgloss.NewStyle().Foreground(s.color).Render("■")+" "+name+
			sText.Render(fmt.Sprintf("%9s", human(s.bytes)))+sDim.Render(fmt.Sprintf("  %4.1f%%", pct)))
	}
	top := make([]string, max(rows, len(legend)))
	pad := strings.Repeat(" ", rows*2)
	off := max(0, (rows-len(legend))/2)
	for r := range top {
		left := pad
		if r < rows {
			left = ring[r]
		}
		right := ""
		if k := r - off; k >= 0 && k < len(legend) {
			right = legend[k]
		}
		top[r] = "  " + left + "    " + right
	}
	return top
}

// listTop is the donut shown above the list, sized to leave the list its room. It pops the
// slice of whatever category the cursor is in. Short terminals get no donut.
func (m *model) listTop(cursorCat Category, haveCursor bool) []string {
	if m.h < 32 || m.w < 70 {
		return nil
	}
	ss := m.slices()
	rows := len(ss)
	switch {
	case m.h >= 46:
		rows = min(rows, 12)
	case m.h >= 38:
		rows = min(rows, 10)
	default:
		rows = min(rows, 8)
	}
	rows = max(rows, 8)
	sel := -1
	for i, sl := range ss {
		if haveCursor && sl.isCat && sl.cat == cursorCat {
			sel = i
		}
	}
	return m.diskTop(ss, sel, rows)
}

func (m *model) viewMap() string {
	ss := m.slices()
	var cats []int
	for i, s := range ss {
		if s.isCat {
			cats = append(cats, i)
		}
	}
	if len(cats) == 0 {
		return m.header() + "\n\n  " + m.spin.View() + sDim.Render(" measuring…")
	}
	m.mapSel = max(0, min(m.mapSel, len(cats)-1))
	sel := cats[m.mapSel]

	top := m.diskTop(ss, sel, m.donutRows())

	tmRows := max(4, m.h-3-len(top)-4)
	tmCols := max(20, m.w-4)
	s := ss[sel]
	title := "  " + lipgloss.NewStyle().Foreground(s.color).Bold(true).Render(s.name) + sDim.Render("  ·  "+human(s.bytes)+", biggest first")
	tm := treemap(m.mapItems(s.cat, tmCols, tmRows), s.color, tmCols, tmRows)
	for i := range tm {
		tm[i] = "  " + tm[i]
	}
	keys := sDim.Render("↑↓ pick a category   enter show in the list   tab list   q quit")
	if m.flash != "" {
		keys = sYellow.Render(m.flash)
	}
	return m.header() + "\n\n" + strings.Join(top, "\n") + "\n\n" + title + "\n" + strings.Join(tm, "\n") + "\n" + spread("", keys, m.w)
}
