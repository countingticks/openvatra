// Command searcheval replays recorded web searches through the pipeline a chat uses and prints how often the block
// the model reads holds the answer. It is a dev tool behind `npm run eval:search`: not bundled, not run by CI.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const defaultContext = 32768

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("searcheval", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("fixtures", "../private/eval/search", "folder of recorded questions, searches and pages")
	only := fs.String("only", "", "comma-separated question ids")
	context := fs.Int("context", defaultContext, "context size in tokens; the block may use a fifth of it")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	fx, err := loadFixtures(*dir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	questions := fx.questions
	if *only != "" {
		var kept []question
		for _, id := range strings.Split(*only, ",") {
			id = strings.TrimSpace(id)
			q, ok := fx.find(id)
			if !ok {
				fmt.Fprintln(stderr, "unknown question: "+id)
				return 1
			}
			kept = append(kept, q)
		}
		questions = kept
	}
	return replayAll(questions, fx, *context, stdout, stderr)
}
