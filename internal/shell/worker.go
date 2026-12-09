package shell

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/rpc"
	"os"
	"os/exec"
	"runtime/debug"
	"sync"
	"time"

	"goremote/internal/transport"
)

const WorkerArg = "--goremote-shell-worker"

type EvalInput struct {
	Source   string
	Bindings map[string]transport.CatalogEntry
	Inspect  bool
	Hint     string
}

type EvalOutput struct {
	Value json.RawMessage
	Text  string
	Error string
}

type CallInput struct {
	Symbol string
	Args   json.RawMessage
}

type CallOutput struct {
	Results     json.RawMessage
	Message     string
	Application bool
	Failure     string
}

// WorkerMain serves a single local Go session on inherited private pipes.
func WorkerMain() error {
	debug.SetMemoryLimit(128 << 20)
	input := os.NewFile(3, "evaluation requests")
	output := os.NewFile(4, "evaluation responses")
	calls := rpc.NewClient(pipePair{os.NewFile(6, "call responses"), os.NewFile(5, "call requests")})
	defer calls.Close()

	session, err := newGoSession(calls)
	if err != nil {
		return err
	}
	server := rpc.NewServer()
	if err := server.RegisterName("Go", session); err != nil {
		return err
	}
	server.ServeConn(pipePair{input, output})
	return nil
}

type pipePair struct {
	read  *os.File
	write *os.File
}

func (p pipePair) Read(b []byte) (int, error)  { return p.read.Read(b) }
func (p pipePair) Write(b []byte) (int, error) { return p.write.Write(b) }
func (p pipePair) Close() error                { return errors.Join(p.read.Close(), p.write.Close()) }

type shellWorker struct {
	cmd    *exec.Cmd
	client *rpc.Client
	bridge *appBridge
	done   chan struct{}
}

func startWorker(ctx context.Context, app App, cache *signatureCache, output, diagnostic io.Writer) (*shellWorker, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(executable, WorkerArg)
	setWorkerProcessGroup(cmd)
	cmd.Stdout, cmd.Stderr = output, diagnostic
	cmd.WaitDelay = 200 * time.Millisecond
	var files []*os.File
	defer func() {
		for _, file := range files {
			if file != nil {
				file.Close()
			}
		}
	}()
	for range 4 {
		read, write, err := os.Pipe()
		if err != nil {
			return nil, err
		}
		files = append(files, read, write)
	}
	cmd.ExtraFiles = []*os.File{files[0], files[3], files[5], files[6]}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	lifetime, cancel := context.WithCancel(ctx)
	bridge := &appBridge{app: app, lifetime: lifetime, lost: make(chan struct{}), cache: cache}
	server := rpc.NewServer()
	if err := server.RegisterName("App", bridge); err != nil {
		cancel()
		killWorkerProcessGroup(cmd)
		_ = cmd.Wait()
		return nil, err
	}
	worker := &shellWorker{
		cmd: cmd, bridge: bridge, done: make(chan struct{}),
		client: rpc.NewClient(pipePair{files[2], files[1]}),
	}
	go server.ServeConn(pipePair{files[4], files[7]})
	for _, index := range []int{1, 2, 4, 7} {
		files[index] = nil
	}
	go func() {
		_ = cmd.Wait()
		cancel()
		close(worker.done)
	}()
	return worker, nil
}

func (w *shellWorker) close() {
	_ = w.client.Close()
	select {
	case <-w.done:
	default:
		killWorkerProcessGroup(w.cmd)
		<-w.done
	}
}

func (w *shellWorker) evaluate(ctx context.Context, input EvalInput) (result EvalOutput, lostState bool, err error) {
	w.bridge.mu.Lock()
	w.bridge.current = ctx
	w.bridge.mu.Unlock()
	defer func() {
		w.bridge.mu.Lock()
		w.bridge.current = nil
		w.bridge.mu.Unlock()
	}()
	request := w.client.Go("Go.Evaluate", input, &result, nil)
	select {
	case <-w.bridge.lost:
		return EvalOutput{}, false, transport.ErrDisconnected
	case <-ctx.Done():
		select {
		case call := <-request.Done:
			return EvalOutput{}, call.Error != nil, ctx.Err()
		case <-time.After(150 * time.Millisecond):
			w.close()
			return EvalOutput{}, true, ctx.Err()
		case <-w.bridge.lost:
			return EvalOutput{}, false, transport.ErrDisconnected
		}
	case call := <-request.Done:
		select {
		case <-w.bridge.lost:
			return EvalOutput{}, false, transport.ErrDisconnected
		default:
		}
		if call.Error != nil {
			return EvalOutput{}, true, fmt.Errorf("evaluation worker exited: %w", call.Error)
		}
		return result, false, nil
	}
}

type signatureCache struct {
	sync.Mutex
	signatures map[string]*transport.Signature
}

type appBridge struct {
	app      App
	lifetime context.Context
	lost     chan struct{}
	once     sync.Once
	mu       sync.Mutex
	current  context.Context
	cache    *signatureCache
}

func (b *appBridge) context() context.Context {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.current != nil {
		return b.current
	}
	return b.lifetime
}

func (b *appBridge) disconnect(err error) {
	if errors.Is(err, transport.ErrDisconnected) {
		b.once.Do(func() { close(b.lost) })
	}
}

func (b *appBridge) Describe(symbol string, reply *transport.Signature) error {
	if b.app.Describe == nil {
		return errors.New("upgrade the attached Go Remote listener to use typed calls")
	}
	b.cache.Lock()
	signature := b.cache.signatures[symbol]
	b.cache.Unlock()
	if signature != nil {
		*reply = *signature
		return nil
	}
	signature, err := b.app.Describe(b.context(), symbol)
	if err != nil {
		b.disconnect(err)
		return err
	}
	if signature == nil {
		return errors.New("missing call signature")
	}
	b.cache.Lock()
	b.cache.signatures[symbol] = signature
	b.cache.Unlock()
	*reply = *signature
	return nil
}

func (b *appBridge) Invoke(input CallInput, reply *CallOutput) error {
	if b.app.Call == nil {
		return errors.New("calls are disabled")
	}
	results, err := b.app.Call(b.context(), input.Symbol, input.Args)
	reply.Results = results
	var application *transport.ApplicationError
	switch {
	case errors.As(err, &application):
		reply.Application = true
		reply.Message = application.Message
	case err != nil:
		b.disconnect(err)
		reply.Failure = err.Error()
	}
	return nil
}
