package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/joaobrandt/roketto/internal/zlib"
)

// search runs one query and prints the hits as a table.
func search(ctx context.Context, acct account, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: roketto search <query>")
	}
	query := strings.Join(args, " ")

	client, err := acct.login(ctx)
	if err != nil {
		return err
	}
	res, err := client.Search(ctx, zlib.Query{Text: query})
	if err != nil {
		return err
	}
	if len(res.Books) == 0 {
		fmt.Fprintf(os.Stderr, "no results for %q\n", query)
		return nil
	}
	if err := printBooks(os.Stdout, res.Books); err != nil {
		return err
	}
	if res.More {
		fmt.Fprintln(os.Stderr, "more results match; narrow the query to see them")
	}
	return nil
}

// printBooks writes the hits as an aligned table. Fields the site left empty
// print as "-" so the columns stay readable.
func printBooks(out io.Writer, books []zlib.Book) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TITLE\tAUTHOR\tYEAR\tLANG\tFORMAT\tSIZE")
	for _, b := range books {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
			dash(b.Title), dash(b.Author), dash(b.Year),
			dash(b.Language), dash(b.Format), dash(b.Size))
	}
	return w.Flush()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
