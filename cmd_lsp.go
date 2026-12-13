package main

import (
	"flag"
	"io"

	"github.com/benswift/wiz-engine/internal/lsp"
)

// lspCmd serves the Language Server Protocol to an editor over standard input
// and output, for the files in any vault. It checks a file as the editor holds
// it, on every change, and completes fields, their values and links.
func lspCmd(args []string, stdin io.Reader, stdout io.Writer) error {
	rest, err := parse(flag.NewFlagSet("lsp", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return unexpected("lsp", rest[0])
	}
	return lsp.Serve(stdin, stdout, version, now)
}
