package ui2

import (
	"os"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

// A list that refreshes itself has the class htmx-request too, so a rule for every .btn
// below it would fade buttons that nobody pressed.
func TestCSSFadesOnlyPressedButtons(t *testing.T) {
	css, err := os.ReadFile("static/ui2.css")
	require.NoError(t, err)
	require.NotRegexp(t, regexp.MustCompile(`\.htmx-request \.btn\s*[,{][^}]*opacity`), string(css))
	require.Contains(t, string(css), `.htmx-request.btn, form.htmx-request .btn[type="submit"] { opacity: 0.6; }`)
}
