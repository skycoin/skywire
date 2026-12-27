// Package rewardsserver pkg/deployment/rewards/server/svgchart.go c3-app-rewards
package rewardsserver

import (
	"fmt"
	"html"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// Server-rendered inline SVG charts for /stats, with no external JS, CSS or chart library.

// chartColors is the shared palette, matching the pie's leading colors so a version or
// type keeps its color across the page.
var chartColors = []string{
	"#36A2EB", "#FF6384", "#4BC0C0", "#FFCE56", "#9966FF",
	"#FF9F40", "#7BC8A4", "#C9CBCF", "#E7526B", "#45B7D1",
	"#96CEB4", "#D4A5A5", "#9B59B6", "#2ECC71", "#F39C12",
	"#3498DB", "#E74C3C", "#1ABC9C", "#E67E22", "#95A5A6",
}

// chartSeries is one named band or line, aligned index-for-index with the
// chart's label slice.
type chartSeries struct {
	Name  string
	Color string
	// Vals is aligned to chartOpts.Labels. NaN is a gap that breaks the line, since dropping
	// to zero would read as a measured 0 ms.
	Vals []float64
	// Note is appended to the series' <title>, e.g. a peak or current value.
	Note string
}

// chartOpts controls the shared geometry and axis formatting.
type chartOpts struct {
	// Width/Height are viewBox units. The <svg> itself is width:100% so the
	// chart scales to the viewport; the viewBox fixes the aspect ratio.
	Width, Height int
	// Labels are the x-axis categories (dates), one per data index.
	Labels []string
	// FormatY renders a y-axis tick. Defaults to a plain integer.
	FormatY func(float64) string
	// Title is rendered above the chart as an <h3>.
	Title string
	// YAxisLabel is shown under the title, e.g. the unit.
	YAxisLabel string
	// MaxXLabels caps how many x labels are drawn before thinning.
	MaxXLabels int
	// XTicks names the indices to label, overriding even-stride thinning, such as day
	// boundaries in 5-minute series.
	XTicks []int
}

const (
	chartMarginLeft   = 62
	chartMarginRight  = 12
	chartMarginTop    = 10
	chartMarginBottom = 26
)

func (o chartOpts) plotWidth() int  { return o.Width - chartMarginLeft - chartMarginRight }
func (o chartOpts) plotHeight() int { return o.Height - chartMarginTop - chartMarginBottom }

// fmtCoord trims a coordinate to one decimal and drops a trailing ".0". Over
// thousands of points this is a material share of the document size.
func fmtCoord(v float64) string {
	s := strconv.FormatFloat(v, 'f', 1, 64)
	return strings.TrimSuffix(s, ".0")
}

// niceTicks returns up to n round-numbered gridline values spanning 0..max.
func niceTicks(max float64, n int) []float64 {
	if max <= 0 || n <= 0 {
		return []float64{0}
	}
	raw := max / float64(n)
	mag := 1.0
	for mag*10 <= raw {
		mag *= 10
	}
	for mag > raw && mag > 1e-9 {
		mag /= 10
	}
	step := mag
	for _, m := range []float64{1, 2, 2.5, 5, 10} {
		if mag*m >= raw {
			step = mag * m
			break
		}
	}
	var ticks []float64
	for v := 0.0; v <= max*1.0001; v += step {
		ticks = append(ticks, v)
	}
	if len(ticks) == 0 {
		ticks = []float64{0, max}
	}
	return ticks
}

// chartFrame emits the gridlines, y tick labels, x labels and the axis line.
// Shared by the stacked-area and line renderers so both read identically.
func chartFrame(sb *strings.Builder, o chartOpts, vmax float64) {
	iw, ih := o.plotWidth(), o.plotHeight()
	formatY := o.FormatY
	if formatY == nil {
		formatY = func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	}
	yOf := func(v float64) float64 {
		if vmax <= 0 {
			return float64(chartMarginTop + ih)
		}
		return float64(chartMarginTop) + float64(ih) - v/vmax*float64(ih)
	}

	for _, t := range niceTicks(vmax, 4) {
		y := fmtCoord(yOf(t))
		fmt.Fprintf(sb, "<line x1='%d' x2='%d' y1='%s' y2='%s' stroke='#333' stroke-dasharray='3 3'/>",
			chartMarginLeft, chartMarginLeft+iw, y, y)
		fmt.Fprintf(sb, "<text x='%d' y='%s' text-anchor='end' fill='#888' font-size='10'>%s</text>",
			chartMarginLeft-6, fmtCoord(yOf(t)+3.5), html.EscapeString(formatY(t)))
	}
	fmt.Fprintf(sb, "<line x1='%d' x2='%d' y1='%d' y2='%d' stroke='#555'/>",
		chartMarginLeft, chartMarginLeft+iw, chartMarginTop+ih, chartMarginTop+ih)

	// X labels, thinned so they cannot overlap.
	n := len(o.Labels)
	if n == 0 {
		return
	}
	if len(o.XTicks) > 0 {
		for _, i := range o.XTicks {
			if i < 0 || i >= n {
				continue
			}
			anchor := "middle"
			if i == 0 {
				anchor = "start"
			} else if i == n-1 {
				anchor = "end"
			}
			fmt.Fprintf(sb, "<text x='%s' y='%d' text-anchor='%s' fill='#888' font-size='10'>%s</text>",
				fmtCoord(chartX(o, i)), o.Height-6, anchor, html.EscapeString(o.Labels[i]))
		}
		return
	}

	maxLabels := o.MaxXLabels
	if maxLabels <= 0 {
		maxLabels = 8
	}
	step := 1
	if n > maxLabels {
		step = (n + maxLabels - 1) / maxLabels
	}
	last := n - 1
	for i := 0; i < n; i += step {
		// Leave the right edge to the final label below, so a thinned label and
		// the last one cannot land on top of each other.
		if i != 0 && last-i < step {
			break
		}
		anchor := "middle"
		if i == 0 {
			anchor = "start"
		}
		fmt.Fprintf(sb, "<text x='%s' y='%d' text-anchor='%s' fill='#888' font-size='10'>%s</text>",
			fmtCoord(chartX(o, i)), o.Height-6, anchor, html.EscapeString(o.Labels[i]))
	}
	if n > 1 {
		fmt.Fprintf(sb, "<text x='%s' y='%d' text-anchor='end' fill='#888' font-size='10'>%s</text>",
			fmtCoord(chartX(o, last)), o.Height-6, html.EscapeString(o.Labels[last]))
	}
}

// svgOpenTag sizes by viewBox with width:100%, as a pixel height would stretch x alone
// and smear the labels.
func svgOpenTag(o chartOpts) string {
	return fmt.Sprintf("<svg viewBox='0 0 %d %d' role='img' style='width:100%%;height:auto;max-width:%dpx;background:#111;'>",
		o.Width, o.Height, o.Width*2)
}

// chartX maps a data index to a viewBox x coordinate.
func chartX(o chartOpts, i int) float64 {
	n := len(o.Labels)
	if n <= 1 {
		return float64(chartMarginLeft + o.plotWidth()/2)
	}
	return float64(chartMarginLeft) + float64(i)/float64(n-1)*float64(o.plotWidth())
}

// renderStackedAreaSVG draws stacked areas as overlapping cumulative paths, largest
// first, which halves the coordinates of ribbons.
func renderStackedAreaSVG(o chartOpts, series []chartSeries) string {
	n := len(o.Labels)
	if n == 0 || len(series) == 0 {
		return "<p style='color:#888;'>No data points.</p>"
	}

	// Cumulative totals, and the running sums each band's upper edge sits at.
	upper := make([][]float64, len(series))
	running := make([]float64, n)
	for si := range series {
		edge := make([]float64, n)
		for i := range n {
			if i < len(series[si].Vals) {
				running[i] += series[si].Vals[i]
			}
			edge[i] = running[i]
		}
		upper[si] = edge
	}
	vmax := 0.0
	for _, v := range running {
		if v > vmax {
			vmax = v
		}
	}
	if vmax <= 0 {
		return "<p style='color:#888;'>No data points.</p>"
	}

	ih := o.plotHeight()
	baseY := float64(chartMarginTop + ih)
	yOf := func(v float64) float64 { return baseY - v/vmax*float64(ih) }

	var sb strings.Builder
	if o.Title != "" {
		fmt.Fprintf(&sb, "<h3>%s</h3>", html.EscapeString(o.Title))
	}
	if o.YAxisLabel != "" {
		fmt.Fprintf(&sb, "<p style='color:#888;font-size:11px;margin:2px 0;'>%s</p>", html.EscapeString(o.YAxisLabel))
	}
	sb.WriteString(svgOpenTag(o))
	chartFrame(&sb, o, vmax)

	// Paint outermost first, so each smaller area leaves exactly that series uncovered.
	for si, serie := range slices.Backward(series) {
		d := cumulativePath(o, upper[si], yOf, baseY)
		if d == "" {
			continue
		}
		fmt.Fprintf(&sb, "<path d='%s' fill='%s' fill-opacity='0.9' stroke='%s' stroke-width='0.4'><title>%s</title></path>",
			d, serie.Color, serie.Color, html.EscapeString(seriesTitle(serie)))
	}
	sb.WriteString("</svg>")
	sb.WriteString(renderChartLegend(series))
	return sb.String()
}

// cumulativePath builds the closed area under one edge, with rounded coordinates. Flat
// runs keep both ends, or the line would slope and misstate the data.
func cumulativePath(o chartOpts, edge []float64, yOf func(float64) float64, baseY float64) string {
	n := len(o.Labels)
	if n == 0 {
		return ""
	}
	xs := make([]int, n)
	ys := make([]int, n)
	for i := range n {
		v := 0.0
		if i < len(edge) {
			v = edge[i]
		}
		xs[i] = int(chartX(o, i) + 0.5)
		ys[i] = int(yOf(v) + 0.5)
	}

	d, emitted := compactPath(xs, ys)
	if emitted == 0 {
		return ""
	}
	if emitted == 1 {
		d.WriteString("L")
	} else {
		d.WriteString(" ")
	}
	fmt.Fprintf(d, "%d %d %d %dZ", xs[n-1], int(baseY+0.5), xs[0], int(baseY+0.5))
	return d.String()
}

// gapY marks an index with no measurement. Real y coordinates are viewBox
// units, always well inside the canvas, so a large sentinel cannot collide.
const gapY = math.MinInt32

// compactPath encodes points as path data, collapsing flat runs to their ends and lifting
// the pen at gapY. It returns the builder and the point count.
func compactPath(xs, ys []int) (*strings.Builder, int) {
	var d strings.Builder
	n := len(ys)
	emitted := 0
	// inSub counts points in the current subpath. 0 needs "M", 1 needs "L", then L is implied.
	inSub := 0
	for i := range n {
		if ys[i] == gapY {
			inSub = 0
			continue
		}
		// Drop only the interior of a flat run. Keeping one end would slope the line and redraw
		// the data.
		if inSub > 0 && i > 0 && i < n-1 && ys[i-1] == ys[i] && ys[i+1] == ys[i] {
			continue
		}
		switch inSub {
		case 0:
			d.WriteString("M")
		case 1:
			d.WriteString("L")
		default:
			d.WriteString(" ")
		}
		fmt.Fprintf(&d, "%d %d", xs[i], ys[i])
		inSub++
		emitted++
	}
	return &d, emitted
}

// renderLineSVG draws one <polyline> per series and a transparent rect per x column with a
// <title> readout, keeping hover without per-pixel elements.
func renderLineSVG(o chartOpts, series []chartSeries, hover []string) string {
	n := len(o.Labels)
	if n == 0 || len(series) == 0 {
		return "<p style='color:#888;'>No data points.</p>"
	}
	vmax := 0.0
	for _, s := range series {
		for _, v := range s.Vals {
			if !math.IsNaN(v) && v > vmax {
				vmax = v
			}
		}
	}
	if vmax <= 0 {
		return "<p style='color:#888;'>No data points.</p>"
	}

	ih := o.plotHeight()
	baseY := float64(chartMarginTop + ih)
	yOf := func(v float64) float64 { return baseY - v/vmax*float64(ih) }

	var sb strings.Builder
	if o.Title != "" {
		fmt.Fprintf(&sb, "<h3>%s</h3>", html.EscapeString(o.Title))
	}
	if o.YAxisLabel != "" {
		fmt.Fprintf(&sb, "<p style='color:#888;font-size:11px;margin:2px 0;'>%s</p>", html.EscapeString(o.YAxisLabel))
	}
	sb.WriteString(svgOpenTag(o))
	chartFrame(&sb, o, vmax)

	for _, s := range series {
		// A <path> rather than a <polyline> so the pen can lift over a gap.
		xs, ys := make([]int, n), make([]int, n)
		measured := 0
		for i := range n {
			v := math.NaN()
			if i < len(s.Vals) {
				v = s.Vals[i]
			}
			xs[i] = int(chartX(o, i) + 0.5)
			if math.IsNaN(v) {
				ys[i] = gapY
				continue
			}
			ys[i] = int(yOf(v) + 0.5)
			measured++
		}
		d, emitted := compactPath(xs, ys)
		if emitted == 0 {
			continue
		}
		fmt.Fprintf(&sb, "<path d='%s' fill='none' stroke='%s' stroke-width='2' stroke-linejoin='round' stroke-linecap='round'><title>%s</title></path>",
			d.String(), s.Color, html.EscapeString(seriesTitle(s)))
		// A single measured point draws no stroke at all, so mark it.
		if measured == 1 {
			for i := range n {
				if ys[i] != gapY {
					fmt.Fprintf(&sb, "<circle cx='%d' cy='%d' r='3' fill='%s'/>", xs[i], ys[i], s.Color)
					break
				}
			}
		}
	}
	writeHoverRects(&sb, o, hover)
	sb.WriteString("</svg>")
	sb.WriteString(renderChartLegend(series))
	return sb.String()
}

// writeHoverRects emits one transparent column per data index whose <title> is
// the readout for that column. Skipped when there is no readout to show.
func writeHoverRects(sb *strings.Builder, o chartOpts, hover []string) {
	n := len(o.Labels)
	if len(hover) == 0 || n == 0 {
		return
	}
	w := float64(o.plotWidth()) / float64(n)
	if w <= 0 {
		return
	}
	for i := 0; i < n && i < len(hover); i++ {
		if hover[i] == "" {
			continue
		}
		x := chartX(o, i) - w/2
		if x < float64(chartMarginLeft) {
			x = float64(chartMarginLeft)
		}
		fmt.Fprintf(sb, "<rect x='%s' y='%d' width='%s' height='%d' fill='transparent'><title>%s</title></rect>",
			fmtCoord(x), chartMarginTop, fmtCoord(w), o.plotHeight(), html.EscapeString(hover[i]))
	}
}

func seriesTitle(s chartSeries) string {
	if s.Note != "" {
		return s.Name + " — " + s.Note
	}
	return s.Name
}

// renderChartLegend renders the swatch list under a chart.
func renderChartLegend(series []chartSeries) string {
	var sb strings.Builder
	sb.WriteString("<div style='margin-top:8px;display:flex;flex-wrap:wrap;gap:6px 14px;font-size:12px;'>")
	for _, s := range series {
		fmt.Fprintf(&sb, "<span style='display:inline-flex;align-items:center;gap:4px;white-space:nowrap;'><span style='display:inline-block;width:11px;height:11px;background:%s;flex-shrink:0;'></span>%s</span>",
			s.Color, html.EscapeString(s.Name))
	}
	sb.WriteString("</div>")
	return sb.String()
}

// shortDate turns 2026-09-04 into 09-04, keeping the year only when it changes
// across the label set.
func shortDates(dates []string) []string {
	out := make([]string, len(dates))
	prevYear := ""
	for i, d := range dates {
		parts := strings.Split(d, "-")
		if len(parts) != 3 {
			out[i] = d
			continue
		}
		if parts[0] != prevYear {
			out[i] = d
			prevYear = parts[0]
			continue
		}
		out[i] = parts[1] + "-" + parts[2]
	}
	return out
}

// sortedMapKeys orders keys by value descending, then name, so output is stable.
func sortedMapKeys[V int | uint64 | float64](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if m[keys[i]] != m[keys[j]] {
			return m[keys[i]] > m[keys[j]]
		}
		return keys[i] < keys[j]
	})
	return keys
}
