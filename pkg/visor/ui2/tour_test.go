package ui2

import (
	"context"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// tourOutline is each step of a tour file with the fields it has, in order,
// as hv-tour.js parses them: "## id" then "Title (wasm)", "More" and so on.
func tourOutline(t *testing.T, name string) []string {
	t.Helper()
	b, err := fs.ReadFile(static, "static/"+name)
	if err != nil {
		t.Fatal(err)
	}
	field := regexp.MustCompile(`^(Title|Body)(?: \((wasm|native)\))?:|^(More|Notice):`)
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		if id, ok := strings.CutPrefix(line, "## "); ok {
			out = append(out, "## "+strings.TrimSpace(id))
		} else if m := field.FindString(line); m != "" && len(out) > 0 {
			out[len(out)-1] += " " + m
		}
	}
	return out
}

// TestTourTranslationsMatch keeps every translated tour in step with the
// English one, so a step added to hv-tour.md is not missing in another language.
func TestTourTranslationsMatch(t *testing.T) {
	english := strings.Join(tourOutline(t, "hv-tour.md"), "\n")
	for _, lang := range []string{"zh"} {
		name := TourText(lang)
		if name != "hv-tour."+lang+".md" {
			t.Fatalf("TourText(%q) = %q", lang, name)
		}
		if got := strings.Join(tourOutline(t, name), "\n"); got != english {
			t.Errorf("%s differs from hv-tour.md in its steps or fields:\n%s\n\nhv-tour.md:\n%s", name, got, english)
		}
	}
	if got := TourText("xx"); got != "hv-tour.md" {
		t.Errorf("TourText of a language with no tour = %q", got)
	}
}

// TestTourLayoutLanguage checks a page in Chinese loads the Chinese tour and
// gives its buttons Chinese labels.
func TestTourLayoutLanguage(t *testing.T) {
	render := func(lang string) string {
		var b strings.Builder
		ctx := With(context.Background(), Page{Lang: lang}, NewCatalog(Translations()))
		if err := Layout("x").Render(ctx, &b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	zh := render("zh")
	for _, want := range []string{`static/hv-tour.zh.md?v=`, `data-label-short="简短导览"`, `data-label-skip="跳过"`} {
		if !strings.Contains(zh, want) {
			t.Errorf("zh page lacks %s", want)
		}
	}
	if en := render("en"); !strings.Contains(en, `static/hv-tour.md?v=`) || !strings.Contains(en, `data-label-short="Short tour"`) {
		t.Error("en page lacks the English tour or labels")
	}
}
