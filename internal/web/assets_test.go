package web

import (
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"
)

// The logo files are served as they are and may be opened directly or shown
// by MCP clients, so they hold plain shapes only: nothing that runs, loads,
// animates or styles. The CSP blocks inline styles on our own pages, but other
// clients render these files without it, and text would depend on the font
// being installed. Anything not on these lists fails the test.
var (
	svgElements   = map[string]bool{"svg": true, "title": true, "rect": true, "circle": true, "ellipse": true, "path": true}
	svgAttributes = map[string]bool{"xmlns": true, "viewBox": true, "width": true, "height": true, "x": true, "y": true, "rx": true, "ry": true, "cx": true, "cy": true, "r": true, "d": true, "fill": true, "fill-opacity": true, "transform": true}
)

func TestAssetSVGsAreShapesOnly(t *testing.T) {
	svgs, _ := fs.Glob(webFiles, "static/assets/*.svg")
	if len(svgs) == 0 {
		t.Fatal("no SVG files found in static/assets")
	}
	for _, name := range svgs {
		data, err := fs.ReadFile(webFiles, name)
		if err != nil {
			t.Fatal(err)
		}
		if err := checkShapesOnly(string(data)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func checkShapesOnly(svg string) error {
	decoder := xml.NewDecoder(strings.NewReader(svg))
	decoder.Strict = true
	root := true
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			if root && (token.Name.Local != "svg" || token.Name.Space != "http://www.w3.org/2000/svg") {
				return errors.New("the root is not an svg element in the SVG namespace")
			}
			root = false
			if !svgElements[token.Name.Local] {
				return errors.New("element <" + token.Name.Local + "> is not allowed")
			}
			for _, attribute := range token.Attr {
				if attribute.Name.Space != "" || !svgAttributes[attribute.Name.Local] {
					return errors.New("attribute " + attribute.Name.Local + " on <" + token.Name.Local + "> is not allowed")
				}
			}
		case xml.Directive, xml.ProcInst:
			return errors.New("directives and processing instructions are not allowed")
		}
	}
}

func TestCheckShapesOnlyRejectsActiveContent(t *testing.T) {
	ns := `xmlns="http://www.w3.org/2000/svg"`
	for _, bad := range []string{
		`<svg ` + ns + `><script>alert(1)</script></svg>`,
		`<svg ` + ns + `><rect style="fill:red"/></svg>`,
		`<svg ` + ns + `><a><animate attributeName="href" values="javascript:alert(1)"/></a></svg>`,
		`<svg ` + ns + `><path onload="alert(1)" d="M0 0"/></svg>`,
		`<svg ` + ns + ` xmlns:xlink="http://www.w3.org/1999/xlink"><use xlink:href="#a"/></svg>`,
		`<!DOCTYPE svg [<!ENTITY a "b">]><svg ` + ns + `/>`,
		`<svg ` + ns + `><text>hi</text></svg>`,
		`<svg><rect/></svg>`,
		`<svg ` + ns + `><rect></svg>`,
	} {
		if checkShapesOnly(bad) == nil {
			t.Errorf("accepted %s", bad)
		}
	}
	if err := checkShapesOnly(`<svg ` + ns + ` viewBox="0 0 64 64"><title>x</title><rect width="64" height="64" rx="16" fill="#191919"/></svg>`); err != nil {
		t.Errorf("rejected a plain shape: %v", err)
	}
}
