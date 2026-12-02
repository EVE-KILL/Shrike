package frontend

import (
	"fmt"
	"strings"
	"testing"
)

func TestEVEBioConvertsLegacyMarkupWithoutExecutableHTML(t *testing.T) {
	input := `u'<font size="24" color="#ff00ff00"><b>Queen</b></font><br>Sir, we\'re surrounded. \u2584 <a href="killReport:123169687:abc">Kill report</a><img src=x onerror="alert(1)"><script>alert(2)</script>'`
	got := renderEVEBio(input)
	for _, want := range []string{`class="eve-bio-magenta eve-bio-xl"`, "<strong>Queen</strong>", "Sir, we&#39;re surrounded", "▄", `href="/kill/123169687"`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, forbidden := range []string{"<script", "<img", "onerror", "alert(1)", "alert(2)", "killReport:"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("unsafe or unconverted %q in %q", forbidden, got)
		}
	}
}

func TestEVEBioShowinfoLinks(t *testing.T) {
	tests := map[string]string{
		"showinfo:587":            "/item/587",
		"showinfo:1385":           "/item/1385",
		"showinfo:2//567":         "/corporation/567",
		"showinfo:3//567":         "/region/567",
		"showinfo:4//567":         "/constellation/567",
		"showinfo:5//567":         "/system/567",
		"showinfo:16159//567":     "/alliance/567",
		"showinfo:99999999//567":  "/item/567",
		"showinfo:1373//":         "",
		"showinfo:1385////other":  "",
		"showinfo:34574//123/456": "",
	}
	for _, typeID := range []int{1373, 1374, 1375, 1376, 1377, 1378, 1379, 1380, 1381, 1382, 1383, 1384, 1385, 1386, 34574} {
		tests[fmt.Sprintf("showinfo:%d//91919239", typeID)] = "/character/91919239"
	}
	for link, want := range tests {
		got := renderEVEBio(`<a href="` + link + `">Pilot or item</a>`)
		if !strings.Contains(got, "Pilot or item") ||
			(want == "" && strings.Contains(got, "href=")) ||
			(want != "" && !strings.Contains(got, `href="`+want+`"`)) {
			t.Errorf("%s rendered %q, want target %q", link, got, want)
		}
	}
}
