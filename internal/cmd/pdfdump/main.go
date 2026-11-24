// Command pdfdump prints a PDF's internals with docsight's parser, for
// debugging extraction:
//
//	pdfdump -fonts FILE        fonts used by each page, with ToUnicode maps
//	pdfdump -ops PAGE FILE     a page's content operators
//	pdfdump -obj NUM FILE      one object, and a stream's decoded data
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/ddombrow/malachi-docsight/pdf"
)

func main() {
	fonts := flag.Bool("fonts", false, "print each page's fonts")
	ops := flag.Int("ops", 0, "print the content operators of this page (1-based)")
	obj := flag.Int("obj", -1, "print this object")
	password := flag.String("password", "", "password for an encrypted file")
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	data, err := os.ReadFile(flag.Arg(0))
	if err != nil {
		fail(err)
	}
	doc, err := pdf.OpenBytes(data, *password)
	if err != nil {
		fail(err)
	}
	fmt.Printf("repaired=%v trailer=%s\n", doc.Repaired, pdf.Format(doc.Trailer()))
	pages := doc.Pages()
	fmt.Printf("%d pages\n", len(pages))
	if *obj >= 0 {
		o := doc.Resolve(pdf.Ref{Num: *obj})
		fmt.Println(pdf.Format(o))
		if s, ok := o.(*pdf.Stream); ok {
			b, err := s.Decode()
			fmt.Printf("--- decoded (%d bytes, err %v)\n%s\n", len(b), err, b)
		}
	}
	if *fonts {
		for i, p := range pages {
			for name, f := range doc.Dict(p.Resources["Font"]) {
				fd := doc.Dict(f)
				fmt.Printf("page %d %s %v: %s\n", i+1, name, f, pdf.Format(fd))
				for _, d := range doc.Array(fd["DescendantFonts"]) {
					fmt.Printf("  descendant: %s\n", pdf.Format(doc.Dict(d)))
				}
				if enc := doc.Dict(fd["Encoding"]); enc != nil {
					fmt.Printf("  encoding: %s\n", pdf.Format(enc))
				}
				if s := doc.Stream(fd["ToUnicode"]); s != nil {
					b, _ := s.Decode()
					fmt.Printf("  ToUnicode:\n%s\n", b)
				}
			}
		}
	}
	if *ops > 0 && *ops <= len(pages) {
		pdf.Ops(pages[*ops-1].Content(), func(op pdf.Op) bool {
			fmt.Print(op.Name)
			for _, a := range op.Args {
				fmt.Print(" ", pdf.Format(a))
			}
			fmt.Println()
			return true
		})
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "pdfdump:", err)
	os.Exit(1)
}
