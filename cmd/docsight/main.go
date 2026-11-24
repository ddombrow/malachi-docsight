// Command docsight converts documents to Markdown, on the command line or as
// an MCP server over stdio.
//
//	docsight [-allow-fetch] FILE|URI   print the document as Markdown
//	docsight mcp [-allow-fetch]        serve the convert_to_markdown tool
package main

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ddombrow/malachi-docsight/convert"
	"github.com/ddombrow/malachi-docsight/server"
	"github.com/ddombrow/malachi-docsight/source"
)

// Version is set at build time.
var Version = "dev"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "docsight:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	serve := len(args) > 0 && args[0] == "mcp"
	if serve {
		args = args[1:]
	}
	fs := flag.NewFlagSet("docsight", flag.ContinueOnError)
	fs.Usage = func() {
		fmt.Fprint(fs.Output(), "usage:\n  docsight [flags] FILE|URI|-   print a document as Markdown (- reads stdin)\n"+
			"  docsight mcp [flags]          serve the convert_to_markdown tool over stdio\n\nflags:\n")
		fs.PrintDefaults()
	}
	allowFetch := fs.Bool("allow-fetch", false, "allow fetching http and https URLs")
	version := fs.Bool("version", false, "print the version and exit")
	password := fs.String("password", "", "password for an encrypted PDF")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *version {
		fmt.Fprintln(stdout, "docsight", Version)
		return nil
	}
	opts := source.Options{AllowFetch: *allowFetch}
	if serve {
		if fs.NArg() > 0 {
			return fmt.Errorf("mcp takes no arguments")
		}
		s := server.New(server.Options{Version: Version, Source: opts})
		return s.Run(ctx, &mcp.StdioTransport{})
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return fmt.Errorf("expected one document")
	}
	var doc *source.Document
	if fs.Arg(0) == "-" {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return err
		}
		doc = &source.Document{Input: convert.Input{Reader: bytes.NewReader(b), Size: int64(len(b))}}
	} else {
		var err error
		if doc, err = source.Open(ctx, fs.Arg(0), opts); err != nil {
			return err
		}
		defer doc.Close()
	}
	doc.Input.Password = *password
	res, err := convert.Convert(ctx, doc.Input)
	if err != nil {
		return err
	}
	_, err = io.WriteString(stdout, res.Markdown)
	return err
}
