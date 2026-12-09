package shell

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"

	"goremote/internal/transport"
)

// App is a verified shell target and its connection operations.
type App struct {
	transport.Process
	Catalog  func(context.Context) ([]transport.CatalogEntry, error)
	Call     func(context.Context, string, json.RawMessage) (json.RawMessage, error)
	Describe func(context.Context, string) (*transport.Signature, error)
}

// Interactive reports whether the input and output are terminals.
func Interactive(input io.Reader, output io.Writer) bool {
	return isTerminal(input) && isTerminal(output)
}

// Run selects a target and runs the interactive prompt.
func Run(ctx context.Context, input io.ReadCloser, output, diagnostic io.Writer, apps []App) error {
	if len(apps) == 0 {
		return errors.New("no running Go Remote apps found, call goremote.Start() in your app and run it")
	}
	if os.Getenv("TERM") != "dumb" {
		if _, err := io.WriteString(output, "\x1b[?2004h"); err != nil {
			return err
		}
		defer io.WriteString(output, "\x1b[?2004l")
	}
	editor := &editor{input: input, reader: bufio.NewReader(input), out: output, diagnostic: diagnostic}
	style, errorStyle := colorsFor(output), colorsFor(diagnostic)
	app, err := chooseApp(editor, apps, style)
	if errors.Is(err, io.EOF) || errors.Is(err, errInterrupted) {
		return nil
	}
	if err != nil {
		return err
	}
	load, cancelLoad := signal.NotifyContext(ctx, os.Interrupt)
	entries, err := app.Catalog(load)
	cancelLoad()
	if err != nil {
		if errors.Is(err, transport.ErrDisconnected) {
			return printDisconnect(output, app.Process)
		}
		return fmt.Errorf("fetch catalog: %w", err)
	}
	catalog := newCatalog(entries)
	signatures := &signatureCache{signatures: make(map[string]*transport.Signature)}
	var worker *shellWorker
	defer func() {
		if worker != nil {
			worker.close()
		}
	}()
	fmt.Fprintf(output, "Connected to %s (PID %d). Type h() for help.\n",
		style.paint(cyan, safeLabel(app.Name)), app.PID)
	var pending strings.Builder
	for ctx.Err() == nil {
		prompt := "go> "
		if pending.Len() != 0 {
			prompt = "... "
		}
		editor.complete = func(line []rune, pos int) ([]suggestion, int) {
			if worker == nil {
				worker, _ = startWorker(ctx, app, signatures, output, diagnostic)
			}
			return catalog.complete(worker, pending.String(), line, pos)
		}
		editor.disconnected = func() bool {
			if worker == nil {
				return false
			}
			select {
			case <-worker.bridge.lost:
				return true
			default:
				return false
			}
		}
		line, err := editor.read(prompt, style)
		switch {
		case errors.Is(err, transport.ErrDisconnected):
			return printDisconnect(output, app.Process)
		case errors.Is(err, io.EOF):
			return nil
		case errors.Is(err, errInterrupted), errors.Is(err, errInputLimit):
			pending.Reset()
			if errors.Is(err, errInputLimit) {
				fmt.Fprintln(diagnostic, errorStyle.paint(red, "Error: "+err.Error()))
			}
			continue
		case err != nil:
			return err
		}
		if pending.Len() == 0 {
			switch strings.TrimSpace(line) {
			case "":
				continue
			case ":quit":
				return nil
			case ":reset":
				if worker != nil {
					worker.close()
					worker = nil
				}
				fmt.Fprintln(output, "Local state reset.")
				continue
			}
		}
		if pending.Len()+len(line) > maxInputBytes {
			pending.Reset()
			fmt.Fprintln(diagnostic, errorStyle.paint(red, "Error: input exceeds 64 KiB"))
			continue
		}
		pending.WriteString(line)
		if incomplete(pending.String()) {
			pending.WriteByte('\n')
			continue
		}
		command := pending.String()
		pending.Reset()
		editor.save(command)
		if result, ok, err := catalog.catalogCommand(command); ok {
			switch {
			case err != nil:
				fmt.Fprintln(diagnostic, errorStyle.paint(red, "Error: "+safeLabel(err.Error())))
			case result != "":
				fmt.Fprintln(output, result)
			}
			continue
		}
		evalCtx, stop := signal.NotifyContext(ctx, os.Interrupt)
		if worker == nil {
			worker, err = startWorker(ctx, app, signatures, output, diagnostic)
			if err != nil {
				stop()
				return fmt.Errorf("start evaluation worker: %w", err)
			}
		}
		source, inspect := strings.CutPrefix(strings.TrimSpace(command), ":type ")
		input := EvalInput{Source: source, Bindings: catalog.bindings(source), Inspect: inspect}
		if !inspect {
			input.Hint = catalog.hint(source)
		}
		result, lostState, err := worker.evaluate(evalCtx, input)
		interrupted := evalCtx.Err() != nil && ctx.Err() == nil
		stop()
		if lostState {
			worker.close()
			worker = nil
		}
		switch {
		case errors.Is(err, transport.ErrDisconnected):
			return printDisconnect(output, app.Process)
		case interrupted:
			fmt.Fprintln(diagnostic, errorStyle.paint(red, "Interrupted"))
		case err != nil:
			fmt.Fprintln(diagnostic, errorStyle.paint(red, "Error: "+safeLabel(err.Error())))
		case result.Error != "":
			fmt.Fprintln(diagnostic, errorStyle.paint(red, "Error: "+safeLabel(result.Error)))
		case len(result.Value) != 0:
			rendered, err := style.format(result.Value)
			if err != nil {
				return err
			}
			fmt.Fprintln(output, rendered)
		case result.Text != "":
			fmt.Fprintln(output, safeLabel(result.Text))
		}
		if lostState {
			fmt.Fprintln(diagnostic, "Local variables were cleared. The application is still attached.")
		}
	}
	return ctx.Err()
}

func printDisconnect(out io.Writer, process transport.Process) error {
	_, err := fmt.Fprintf(out, "Disconnected from %s (PID %d).\n", safeLabel(process.Name), process.PID)
	return err
}

func chooseApp(editor *editor, apps []App, style palette) (App, error) {
	if len(apps) == 1 {
		return apps[0], nil
	}
	fmt.Fprintln(editor.out, "Running Go Remote apps")
	for index, app := range apps {
		fmt.Fprintf(editor.out, "  %d. %s (PID %d)\n",
			index+1, style.paint(cyan, safeLabel(app.Name)), app.PID)
	}
	for {
		line, err := editor.read("App> ", style)
		if err != nil {
			return App{}, err
		}
		choice, err := strconv.Atoi(strings.TrimSpace(line))
		if err == nil && choice >= 1 && choice <= len(apps) {
			return apps[choice-1], nil
		}
		fmt.Fprintf(editor.diagnostic, "Choose a number from 1 to %d.\n", len(apps))
	}
}
