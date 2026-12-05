package report

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"math/rand"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

// Names as long as real ones get, and longer: Arabic, mixed, and with a line
// break typed into the trip form. Cells never wrap (they shrink to fit), so
// none of these may change a row's height or move a page break.
var longNames = []string{
	"مستودع الشركة الوطنية للبترول — فرع العاشر من رمضان، المنطقة الصناعية الثالثة",
	"محطة وطنية ٦ أكتوبر - الحي المتميز بجوار مسجد الحصري ومول العرب",
	"Watanya Station New Cairo, 5th Settlement — Teseen St. near the AUC gate",
	"شبين الكوم\nطريق طنطا الزراعي",
	"قنا – نجع حمادي – الطريق الصحراوي الغربي الكيلو ١٢٠",
}

var someTerminals = []string{"بدر", "تعاون مسطرد", "الفيوم", "هايكستب", "TAQA Suez Terminal",
	"مصر البترول بور سعيد", "مسطرد\nالجديد", "السويس", "الإسكندرية", "أسيوط", "طنطا", "دمياط", "العين السخنة"}

// variedReport builds a month with many drop-off points of varied sizes: one
// to maxLines routes each (and one of tallLines routes, when set), each
// route with 1 to 70 trips, names short and long.
func variedReport(lang Lang, rnd *rand.Rand, dropOffs, maxLines, terminals, tallLines int) Report {
	rep := Report{Lang: lang, Company: "Apex Transport", Title: "Watanya Trips Report",
		Period: "September 2026", PreparedOn: time.Date(2026, 10, 18, 0, 0, 0, 0, time.UTC),
		SubtotalSingleLines: rnd.Intn(4) == 0}
	tallAt := -1
	if tallLines > 0 {
		tallAt = rnd.Intn(dropOffs)
	}
	no := 1
	for g := 0; g < dropOffs; g++ {
		name := fmt.Sprintf("نقطة %d", g+1)
		if rnd.Intn(3) == 0 {
			name = fmt.Sprintf("%s %d", longNames[rnd.Intn(len(longNames))], g+1)
		}
		lines := 1 + rnd.Intn(maxLines)
		if g == tallAt {
			lines = tallLines
		}
		grp := SummaryGroup{DropOff: name}
		first := rnd.Intn(terminals)
		for k := 0; k < lines; k++ {
			term := someTerminals[(first+k)%terminals] // one route per terminal, as in real data
			sec := TripSection{No: no, Terminal: term, DropOff: name}
			var capSum, amount float64
			for i, n := 0, 1+rnd.Intn(1+rnd.Intn(70)); i < n; i++ { // mostly short, now and then a page or more
				c := []float64{19000, 20000, 24000, 38000}[rnd.Intn(4)]
				cost := c * 183.7 / 1000
				capSum += c
				amount += cost
				sec.Trips = append(sec.Trips, Trip{Date: time.Date(2026, 9, 1+i%30, 0, 0, 0, 0, time.UTC),
					Receipt: strconv.Itoa(610000 + no*100 + i), Driver: longNames[rnd.Intn(len(longNames))],
					Plate: "ن ق ط 4821", Capacity: c, Distance: 120, FeeRate: 183.7, Cost: cost})
			}
			rep.Sections = append(rep.Sections, sec)
			grp.Lines = append(grp.Lines, SummaryLine{No: no, Terminal: term, Trips: len(sec.Trips),
				Capacity: capSum, Distance: 120, FeeIndex: 5, FeeRate: 183.7, Amount: amount})
			no++
		}
		rep.Groups = append(rep.Groups, grp)
	}
	return rep
}

// sheetPages is a written sheet cut into its printed pages.
type sheetPages struct {
	rec   *sheetRecord
	start []int   // first row of each page
	limit float64 // an A4 page's printable height, in sheet points
}

func pagesOf(rec *sheetRecord) sheetPages {
	return sheetPages{rec, append([]int{1}, rec.breaks...),
		(pageH - 2*marginTopBottom*72) / (float64(rec.print.scale) / 100)}
}

func (p sheetPages) page(row int) int {
	n := 0
	for i, s := range p.start {
		if row >= s {
			n = i
		}
	}
	return n
}

func (p sheetPages) height(from, to int) float64 {
	var h float64
	for r := from; r <= to; r++ {
		h += p.rec.heights[r]
	}
	return h
}

// ownerSafety is the owner's print rule (the format-trips-report skill): plan
// pages to 85% of the printable height, so no renderer needs a break of its own.
const ownerSafety = 0.85

// room is the planned height a page offers below the column header: on page
// 1 under the front matter, on later pages under the repeated header. A group
// taller than its room may break; the first group breaks rather than leave
// page 1 with nothing under its front matter.
func (p sheetPages) room(page int) float64 {
	if page == 0 {
		return p.limit*ownerSafety - p.height(1, p.rec.print.titleRow)
	}
	return p.limit*ownerSafety - p.rec.heights[p.rec.print.titleRow]
}

// checkPrintedPages holds for both sheets: every page fits A4 at the print
// scale, and a Letter page too; the PDF (when drawn) has exactly the planned
// pages, each after the first opening with the column header; and the .xlsx
// carries the same page breaks, print titles and A4 setup the PDF was drawn
// from.
//
// The Letter check stands for any renderer that fits less than A4's exact
// printable height: a printer set to Letter, Excel's row rounding. A page
// that overflows there gets a break of the renderer's own, wherever the
// overflow falls: mid-route. That is how the owner's November report split.
func checkPrintedPages(t *testing.T, b *Book, sheet string, header []string, drawPDF bool) sheetPages {
	t.Helper()
	rec := b.sheet[sheet]
	p := pagesOf(rec)
	letter := (792 - 2*marginTopBottom*72) / (float64(rec.print.scale) / 100)
	for i, s := range p.start {
		end := rec.print.lastRow
		if i+1 < len(p.start) {
			end = p.start[i+1] - 1
		}
		h := p.height(s, end)
		if i > 0 {
			h += rec.heights[rec.print.titleRow]
		}
		if h > p.limit {
			t.Errorf("%s: page %d (rows %d-%d) is %.0fpt, over the %.0fpt page", sheet, i+1, s, end, h, p.limit)
		} else if h > letter {
			t.Errorf("%s: page %d (rows %d-%d) fills %.0f%% of A4: a renderer that fits less adds its own break in it",
				sheet, i+1, s, end, 100*h/p.limit)
		}
	}

	if drawPDF {
		_, drawn, err := renderPDFDrawn("t", []*sheetRecord{rec})
		if err != nil {
			t.Fatal(err)
		}
		if len(drawn) != len(p.start) || rec.print.pages != len(p.start) {
			t.Fatalf("%s: PDF draws %d pages, the plan has %d", sheet, len(drawn), len(p.start))
		}
		for i, d := range drawn[1:] {
			if len(d.texts) < len(header) || fmt.Sprint(d.texts[:len(header)]) != fmt.Sprint(header) {
				t.Errorf("%s: page %d does not open with the column header", sheet, i+2)
			}
		}
	}

	data, err := b.XLSX()
	if err != nil {
		t.Fatal(err)
	}
	xl, err := excelize.OpenReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer xl.Close()
	var xlBreaks []int
	idx, _ := xl.GetSheetIndex(sheet)
	raw := zipEntry(t, data, fmt.Sprintf("xl/worksheets/sheet%d.xml", idx+1))
	for _, m := range regexp.MustCompile(`<brk id="(\d+)"[^>]*man="(?:1|true)"`).FindAllSubmatch(raw, -1) {
		n, _ := strconv.Atoi(string(m[1]))
		xlBreaks = append(xlBreaks, n+1) // a break after row n: the page starts at n+1
	}
	if fmt.Sprint(xlBreaks) != fmt.Sprint(rec.breaks) {
		t.Errorf("%s: workbook breaks before rows %v, the PDF before %v", sheet, xlBreaks, rec.breaks)
	}
	titles := ""
	for _, dn := range xl.GetDefinedName() {
		if dn.Name == "_xlnm.Print_Titles" && dn.Scope == sheet {
			titles = dn.RefersTo
		}
	}
	if want := fmt.Sprintf("%s!$%d:$%d", quoteSheet(sheet), rec.print.titleRow, rec.print.titleRow); titles != want {
		t.Errorf("%s: print titles %q, want %q", sheet, titles, want)
	}
	if lay, _ := xl.GetPageLayout(sheet); lay.Size == nil || *lay.Size != 9 {
		t.Errorf("%s: not A4", sheet)
	}
	if bytes.Contains(raw, []byte(`fitToPage="1"`)) || bytes.Contains(raw, []byte(`fitToPage="true"`)) {
		t.Errorf("%s: fit-to-page is on, which makes Excel ignore the manual breaks", sheet)
	}
	return p
}

// checkSummaryGroups: a drop-off point (its lines and its subtotal) never
// spans a page break, unless it is taller than a page; then the subtotal
// still has at least one of its lines above it on its page.
func checkSummaryGroups(t *testing.T, p sheetPages, rep Report) (split int) {
	t.Helper()
	tx := rep.Lang.texts()
	rowOf := map[int]int{} // summary line number → row
	for k, c := range p.rec.cells {
		if n, ok := c.value.(int); ok && k.col == 1 && k.row > p.rec.print.titleRow {
			rowOf[n] = k.row
		}
	}
	for _, g := range rep.Groups {
		first, last := rowOf[g.Lines[0].No], rowOf[g.Lines[len(g.Lines)-1].No]
		if first == 0 || last-first != len(g.Lines)-1 {
			t.Fatalf("%q: lines not found together (rows %d-%d)", g.DropOff, first, last)
		}
		end := last
		if len(g.Lines) > 1 || rep.SubtotalSingleLines {
			end++
			if c := p.rec.cells[cellKey{3, end}]; c == nil || c.value != tx.subtotal {
				t.Fatalf("%q: no subtotal under row %d", g.DropOff, last)
			}
		}
		if p.page(first) == p.page(end) {
			continue
		}
		if h := p.height(first, end); h <= p.room(p.page(first)) {
			t.Errorf("%q (rows %d-%d, %.0fpt) fits on a page but is split across pages %d-%d",
				g.DropOff, first, end, h, p.page(first)+1, p.page(end)+1)
		}
		if p.page(end-1) != p.page(end) || end-1 < first {
			t.Errorf("%q: its subtotal (row %d) sits alone at the top of page %d", g.DropOff, end, p.page(end)+1)
		}
		for _, s := range p.start[p.page(first)+1 : p.page(end)+1] {
			if c := p.rec.cells[cellKey{2, s}]; c == nil || c.value != g.DropOff {
				t.Errorf("%q: the page it continues on (row %d) does not name it", g.DropOff, s)
			}
		}
		split++
	}
	return split
}

// checkDetailRoutes: on Trip Details a drop-off point's routes (their bands,
// trips and Totals) share a page unless together they are taller than one;
// a route never spans a break unless it is taller than a page, and its Total
// keeps trips with it. It returns the drop-off points split that fit on a page.
func checkDetailRoutes(t *testing.T, p sheetPages, rep Report) (split int) {
	t.Helper()
	tx := rep.Lang.texts()
	var bands, totals []int
	for r := p.rec.print.titleRow + 1; r <= p.rec.print.lastRow; r++ {
		c := p.rec.cells[cellKey{1, r}]
		switch {
		case c == nil:
		case c.value == tx.total:
			totals = append(totals, r)
		case c.f.bg == clrNavy && (len(bands) == len(totals)): // a route's first band, not a "continued" one
			bands = append(bands, r)
		}
	}
	if len(bands) != len(totals) || len(bands) != len(rep.Sections) {
		t.Fatalf("found %d route bands and %d totals for %d routes", len(bands), len(totals), len(rep.Sections))
	}
	names := map[any]bool{}
	for _, sec := range rep.Sections {
		names[sec.DropOff] = true
	}
	for _, s := range p.start[1:] {
		if c := p.rec.cells[cellKey{2, s}]; c == nil || !names[c.value] {
			t.Errorf("page starting at row %d does not open with a route band naming its drop-off point", s)
		}
	}
	for i := range bands {
		first, end := bands[i], totals[i]
		if p.page(first) == p.page(end) {
			continue
		}
		if h := p.height(first, end); h <= p.room(p.page(first)) {
			t.Errorf("route %d (rows %d-%d, %.0fpt) fits on a page but is split", i+1, first, end, h)
		}
		if p.page(end-1) != p.page(end) || p.start[p.page(end)] >= end-1 {
			t.Errorf("route %d: its total (row %d) has no trip with it on page %d", i+1, end, p.page(end)+1)
		}
	}
	for i := 0; i < len(bands); {
		j, name := i, strings.TrimSpace(rep.Sections[i].DropOff)
		for j+1 < len(bands) && strings.TrimSpace(rep.Sections[j+1].DropOff) == name {
			j++
		}
		first, last := bands[i], totals[j]
		// The gap row after the last Total counts: the planner reserves it.
		if h := p.height(first, last+1); p.page(first) != p.page(last) && h <= p.room(p.page(first)) {
			t.Errorf("drop-off %q (routes %d-%d, %.0fpt) fits on a page but is split across pages %d-%d",
				name, i+1, j+1, h, p.page(first)+1, p.page(last)+1)
			split++
		}
		i = j + 1
	}
	return split
}

func zipEntry(t *testing.T, data []byte, name string) []byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := zr.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	b, _ := io.ReadAll(f)
	return b
}

func summaryHeader(tx *texts) []string {
	return []string{tx.hNo, tx.hDropOff, tx.hTerminal, tx.hTrips, tx.hCapacity, tx.hDistance, tx.hFeeIdx, tx.hFeeRate, tx.hAmount}
}

func detailsHeader(tx *texts) []string {
	return []string{tx.hNo, tx.hDate, tx.hReceipt, tx.hDriver, tx.hPlate, tx.hCapacity, tx.hDistanceKm, tx.hFeeRate, tx.hCost}
}

// buildBoth writes both Watanya sheets and checks their printed pages.
func buildBoth(t *testing.T, rep Report, drawPDF bool) (summary, details sheetPages) {
	t.Helper()
	b := NewBook()
	t.Cleanup(func() { b.Close() })
	names := [2]string{"Summary", "Trip Details"}
	if _, err := b.Summary(names[0], rep); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Details(names[1], rep); err != nil {
		t.Fatal(err)
	}
	tx := rep.Lang.texts()
	return checkPrintedPages(t, b, names[0], summaryHeader(tx), drawPDF),
		checkPrintedPages(t, b, names[1], detailsHeader(tx), drawPDF)
}

// Many drop-off points of varied sizes, in both languages: no group spans a
// page break, in the PDF or the workbook, nor needs one a renderer adds.
func TestNoGroupSpansAPageBreak(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261205))
	multi := 0
	for it := 0; it < 40; it++ {
		rep := variedReport(Lang(it%2), rnd, 1+rnd.Intn(60), 1+rnd.Intn(6), 1+rnd.Intn(len(someTerminals)), 0)
		sp, dp := buildBoth(t, rep, it%8 == 0) // drawing every PDF would take a minute
		if n := checkSummaryGroups(t, sp, rep); n > 0 {
			t.Errorf("report %d: %d drop-off points split, none is taller than a page", it, n)
		}
		checkDetailRoutes(t, dp, rep)
		if len(sp.start) > 1 {
			multi++
		}
	}
	if multi < 15 {
		t.Errorf("only %d of the reports ran the Summary past one page", multi)
	}
}

// shapedLikeNovember is synthetic data in the shape of the owner's November
// 2026 export, whose Trip Details split a route when printed: 160 routes over
// about 90 drop-off points (one to seven routes each, numbered stations such
// as "... 1" and "... 2" side by side), mostly one to nine trips a route,
// a few up to 27, and long Arabic names.
func shapedLikeNovember(lang Lang) Report {
	rnd := rand.New(rand.NewSource(1126))
	rep := Report{Lang: lang, Company: "Apex Transport", Title: "Watanya Trips Report",
		Period: "November 2026", PreparedOn: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}
	terms := someTerminals[:6]
	no := 1
	for g := 0; no <= 160; g++ {
		name := fmt.Sprintf("%s %d", longNames[g%len(longNames)], g%3+1)
		lines := []int{1, 1, 1, 2, 2, 2, 3, 3, 4, 7}[rnd.Intn(10)]
		grp := SummaryGroup{DropOff: name}
		for k := 0; k < lines && no <= 160; k++ {
			trips := []int{1, 2, 3, 4, 1, 2, 3, 4, 2, 3, 5, 6, 7, 8, 9}[rnd.Intn(15)]
			if rnd.Intn(16) == 0 {
				trips = 10 + rnd.Intn(18)
			}
			sec := TripSection{No: no, Terminal: terms[rnd.Intn(len(terms))], DropOff: name}
			var capSum, amount float64
			for i := 0; i < trips; i++ {
				c := []float64{19000, 20000, 24000, 38000}[rnd.Intn(4)]
				capSum += c
				amount += c * 156.2 / 1000
				sec.Trips = append(sec.Trips, Trip{Date: time.Date(2026, 11, 1+i%30, 0, 0, 0, 0, time.UTC),
					Receipt: strconv.Itoa(700000 + no*40 + i), Driver: "محمد عبد الله السيد", Plate: "ن ق ط 4821",
					Capacity: c, Distance: 140, FeeRate: 156.2, Cost: c * 156.2 / 1000})
			}
			rep.Sections = append(rep.Sections, sec)
			grp.Lines = append(grp.Lines, SummaryLine{No: no, Terminal: sec.Terminal, Trips: trips,
				Capacity: capSum, Distance: 140, FeeIndex: 6, FeeRate: 156.2, Amount: amount})
			no++
		}
		rep.Groups = append(rep.Groups, grp)
	}
	return rep
}

func TestNovemberShapePrintsWhole(t *testing.T) {
	for _, lang := range []Lang{English, Arabic} {
		rep := shapedLikeNovember(lang)
		sp, dp := buildBoth(t, rep, true)
		if n := checkSummaryGroups(t, sp, rep); n > 0 {
			t.Errorf("%d drop-off points split", n)
		}
		if n := checkDetailRoutes(t, dp, rep); n > 0 {
			t.Errorf("%d drop-off points split on Trip Details", n)
		}
		if len(dp.start) < 20 {
			t.Errorf("Trip Details has %d pages; the shape should run past 20", len(dp.start))
		}
	}
}

// A drop-off point with more routes than a page holds breaks, under the
// repeated column header, with its subtotal never alone on a page; and a
// first drop-off too tall for the room under page 1's front matter (many
// terminals) splits rather than failing the export.
func TestTallGroupBreaksCleanly(t *testing.T) {
	rnd := rand.New(rand.NewSource(7))
	for _, c := range []struct {
		name                                     string
		dropOffs, maxLines, terminals, tallLines int
	}{
		{"tall group", 30, 3, 6, 70},
		{"tall group, many terminals", 8, 3, len(someTerminals), 70},
		{"first group under a long front page", 1, 1, len(someTerminals), 30},
	} {
		for _, lang := range []Lang{English, Arabic} {
			rep := variedReport(lang, rnd, c.dropOffs, c.maxLines, c.terminals, c.tallLines)
			b := NewBook()
			if _, err := b.Summary("S", rep); err != nil {
				t.Errorf("%s: %v", c.name, err)
				continue
			}
			p := checkPrintedPages(t, b, "S", summaryHeader(lang.texts()), true)
			if n := checkSummaryGroups(t, p, rep); n != 1 {
				t.Errorf("%s: %d drop-off points split, want exactly the tall one", c.name, n)
			}
			b.Close()
		}
	}
}
