// Command chezmoi-lsp-lsp wraps a language server so that it can be used on
// chezmoi templates.
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"runtime/debug"

	"github.com/labruzese/chezmoi-lsp-lsp/internal/chezmoi"
	"github.com/labruzese/chezmoi-lsp-lsp/internal/proxy"
)

// version is set by release builds.
var version = ""

func buildVersion() string {
	if version != "" {
		return version
	}
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "devel"
}

func main() {
	flags := flag.NewFlagSet("chezmoi-lsp-lsp", flag.ExitOnError)
	dialect := flags.String("dialect", "chezmoi", "template `dialect`: chezmoi, or gotmpl for plain Go templates")
	binary := flags.String("chezmoi", "chezmoi", "chezmoi `binary` used to read template data")
	noChezmoi := flags.Bool("no-chezmoi", false, "never run chezmoi")
	noVariants := flags.Bool("no-variants", false, "do not check the branches of if/else separately")
	maxVariants := flags.Int("max-variants", 4, "check at most `n` combinations of branches")
	logFile := flags.String("log-file", "", "write the log to `file` instead of standard error")
	showVersion := flags.Bool("version", false, "print the version and exit")
	zsh := flags.String("zsh", "zsh", "zsh `binary` used to check the syntax of zsh templates")
	noZsh := flags.Bool("no-zsh", false, "never run zsh")
	flags.Usage = func() {
		fmt.Fprintf(flags.Output(), "Usage: chezmoi-lsp-lsp [flags] [-- server [args]]\n\nWraps the stdio language server given by its command line. Without one there\nare only the template features.\n\nFlags:\n")
		flags.PrintDefaults()
	}
	flags.Parse(os.Args[1:])

	if *showVersion {
		fmt.Println("chezmoi-lsp-lsp", buildVersion())
		return
	}
	usage := func(message string) {
		fmt.Fprintln(os.Stderr, "chezmoi-lsp-lsp:", message)
		flags.Usage()
		os.Exit(2)
	}
	d := chezmoi.Dialect(*dialect)
	if d != chezmoi.Chezmoi && d != chezmoi.GoTmpl {
		usage("unknown dialect " + *dialect)
	}

	var logWriter io.Writer = os.Stderr
	if *logFile != "" {
		f, err := os.OpenFile(*logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			fmt.Fprintln(os.Stderr, "chezmoi-lsp-lsp:", err)
			os.Exit(1)
		}
		defer f.Close()
		logWriter = f
	}
	logger := log.New(logWriter, "chezmoi-lsp-lsp: ", log.LstdFlags)

	path := ""
	if !*noChezmoi && d == chezmoi.Chezmoi {
		if p, err := exec.LookPath(*binary); err == nil {
			path = p
		} else {
			logger.Printf("running without chezmoi: %v", err)
		}
	}
	zshPath := ""
	if !*noZsh {
		zshPath, _ = exec.LookPath(*zsh)
	}
	if *noVariants {
		*maxVariants = 1
	}
	code := proxy.New(proxy.Options{
		Command:     flags.Args(),
		Dialect:     d,
		MaxVariants: *maxVariants,
		Chezmoi:     path,
		Zsh:         zshPath,
		Logf:        logger.Printf,
		Stderr:      logWriter,
		Version:     buildVersion(),
	}).Run(os.Stdin, os.Stdout)
	os.Exit(code)
}
