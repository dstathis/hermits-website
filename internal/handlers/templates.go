package handlers

import (
	"html/template"
	"path/filepath"
)

// layoutFile is the outer page template. It is the root of every page template
// set, so it must be the first file parsed (see ParsePage).
const layoutFile = "layout.html"

// sharedPartials are parsed into every page template set. Anything listed here
// is available to every page without the call site naming it, which is what
// stops a partial from being present on one page and missing from another —
// the way the subscribe honeypot was once live on the home page but not on the
// events page.
var sharedPartials = []string{"_subscribe_form.html", "subscribe_result.html"}

// ParsePage builds the template set for one or more page templates: the layout,
// every shared partial, then the named pages. Pages are parsed separately from
// each other (one call per page) so their competing "content" block definitions
// don't collide.
//
// Names are de-duplicated, so a caller may still name a shared partial
// explicitly without parsing it twice.
func ParsePage(dir string, funcs template.FuncMap, pages ...string) (*template.Template, error) {
	names := append([]string{layoutFile}, sharedPartials...)
	names = append(names, pages...)

	seen := make(map[string]bool, len(names))
	paths := make([]string, 0, len(names))
	for _, n := range names {
		if seen[n] {
			continue
		}
		seen[n] = true
		paths = append(paths, filepath.Join(dir, n))
	}

	// The set's root template must be the layout, so name it after the first file.
	return template.New(layoutFile).Funcs(funcs).ParseFiles(paths...)
}
