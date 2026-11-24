package convert

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"path"
	"strings"
)

// maxPart bounds how much one part of a zip-based document may decompress
// to, so a small crafted file cannot exhaust memory.
const maxPart = 256 << 20

// pkg is an opened zip-based document (OOXML or EPUB).
type pkg struct {
	zr    *zip.Reader
	files map[string]*zip.File
}

func openPkg(in Input) (*pkg, error) {
	zr, err := zip.NewReader(in.Reader, in.Size)
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	p := &pkg{zr: zr, files: make(map[string]*zip.File, len(zr.File))}
	for _, f := range zr.File {
		p.files[f.Name] = f
	}
	return p, nil
}

// read returns the named part, or nil and no error if it is absent.
func (p *pkg) read(name string) ([]byte, error) {
	f := p.files[strings.TrimPrefix(name, "/")]
	if f == nil {
		return nil, nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", name, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(io.LimitReader(rc, maxPart+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	if len(b) > maxPart {
		return nil, fmt.Errorf("read %s: part larger than %d MB", name, maxPart>>20)
	}
	return b, nil
}

// xml parses the named part, or returns nil and no error if it is absent.
func (p *pkg) xml(name string) (*node, error) {
	b, err := p.read(name)
	if err != nil || b == nil {
		return nil, err
	}
	n, err := parseXML(b)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", name, err)
	}
	return n, nil
}

// rels reads the relationships of part (OPC), mapping each id to its target
// resolved against part's directory. External targets, such as hyperlinks,
// are kept as written.
func (p *pkg) rels(part string) (map[string]rel, error) {
	dir, file := path.Split(part)
	root, err := p.xml(dir + "_rels/" + file + ".rels")
	if err != nil || root == nil {
		return map[string]rel{}, err
	}
	out := map[string]rel{}
	for _, r := range root.all("Relationship") {
		target := r.attr("Target")
		external := r.attr("TargetMode") == "External"
		if !external {
			target = resolve(dir, target)
		}
		out[r.attr("Id")] = rel{target: target, typ: path.Base(r.attr("Type")), external: external}
	}
	return out, nil
}

type rel struct {
	target   string
	typ      string // last segment of the relationship type, such as "slide"
	external bool
}

// resolve joins a relative part reference to the directory it is relative to.
func resolve(dir, target string) string {
	if strings.HasPrefix(target, "/") {
		return strings.TrimPrefix(path.Clean(target), "/")
	}
	return strings.TrimPrefix(path.Join(dir, target), "/")
}

// node is an element of a parsed XML part. Names are local, without their
// namespace prefix: the formats read here never use one name for two things.
type node struct {
	name     string
	attrs    []xml.Attr
	children []*node
	text     string // character data directly inside this element
}

// parseXML builds a tree from an XML part. It reads raw tokens and
// resolves namespaces itself, so that a stray or mismatched end tag, which
// real files have, closes up to the element it names instead of failing
// the whole part.
func parseXML(b []byte) (*node, error) {
	d := xml.NewDecoder(strings.NewReader(string(b)))
	d.Strict = false
	d.Entity = xml.HTMLEntity
	root := &node{}
	stack := []*node{root}
	scopes := []map[string]string{{"xml": "http://www.w3.org/XML/1998/namespace"}}
	resolve := func(prefix string) string {
		for i := len(scopes) - 1; i >= 0; i-- {
			if uri, ok := scopes[i][prefix]; ok {
				return uri
			}
		}
		return prefix
	}
	for {
		tok, err := d.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			if len(root.children) > 0 {
				break // keep what parsed before the damage
			}
			return nil, err
		}
		top := stack[len(stack)-1]
		switch t := tok.(type) {
		case xml.StartElement:
			scope := map[string]string{}
			for _, a := range t.Attr {
				switch {
				case a.Name.Space == "xmlns":
					scope[a.Name.Local] = a.Value
				case a.Name.Space == "" && a.Name.Local == "xmlns":
					scope[""] = a.Value
				}
			}
			scopes = append(scopes, scope)
			attrs := make([]xml.Attr, len(t.Attr))
			for i, a := range t.Attr {
				if a.Name.Space != "" && a.Name.Space != "xmlns" {
					a.Name.Space = resolve(a.Name.Space)
				}
				attrs[i] = a
			}
			n := &node{name: t.Name.Local, attrs: attrs}
			top.children = append(top.children, n)
			stack = append(stack, n)
		case xml.EndElement:
			// Close up to the nearest open element of this name; an end
			// tag matching nothing open is ignored.
			for i := len(stack) - 1; i > 0; i-- {
				if stack[i].name == t.Name.Local {
					stack = stack[:i]
					scopes = scopes[:i]
					break
				}
			}
		case xml.CharData:
			top.text += string(t)
		}
	}
	return root, nil
}

func (n *node) attr(local string) string {
	if n == nil {
		return ""
	}
	for _, a := range n.attrs {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// rid returns the r:id attribute, which names a relationship. It is told
// apart by namespace from a plain id attribute on the same element.
func (n *node) rid() string {
	if n == nil {
		return ""
	}
	for _, a := range n.attrs {
		if a.Name.Local == "id" && strings.HasSuffix(a.Name.Space, "/relationships") {
			return a.Value
		}
	}
	return ""
}

// kids returns the direct children; a missing (nil) node has none.
func (n *node) kids() []*node {
	if n == nil {
		return nil
	}
	return n.children
}

// str returns the character data directly inside n; a missing node has none.
func (n *node) str() string {
	if n == nil {
		return ""
	}
	return n.text
}

// child returns the first direct child named name, or nil.
func (n *node) child(name string) *node {
	if n == nil {
		return nil
	}
	for _, c := range n.children {
		if c.name == name {
			return c
		}
	}
	return nil
}

// path follows a chain of direct children.
func (n *node) path(names ...string) *node {
	for _, name := range names {
		n = n.child(name)
	}
	return n
}

// all returns every descendant named name, in document order.
func (n *node) all(name string) []*node {
	var out []*node
	var walk func(*node)
	walk = func(m *node) {
		for _, c := range m.children {
			if c.name == name {
				out = append(out, c)
			}
			walk(c)
		}
	}
	if n != nil {
		walk(n)
	}
	return out
}

// textOf concatenates the text of every descendant element named name, such
// as every <t> in a run of formatted text.
func (n *node) textOf(name string) string {
	var b strings.Builder
	for _, t := range n.all(name) {
		b.WriteString(t.text)
	}
	return b.String()
}
