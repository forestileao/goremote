package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"goremote/registry"
)

// A stopped listener can still have a non-cooperative call running.
var callActive atomic.Bool

type callTarget struct {
	fn         reflect.Value
	args       []reflect.Type
	hasContext bool
	hasError   bool
}

type invoker struct {
	ctx       context.Context
	cancel    context.CancelFunc
	targets   map[string]callTarget
	timeout   time.Duration
	typesOnce sync.Once
	types     map[string]reflect.Type
}

func prepareCalls(all bool, allowed []string, symbols []registry.Symbol) (*invoker, error) {
	if all && allowed != nil {
		return nil, errors.New("cannot combine all exported calls with a read-only allowlist")
	}
	if !all && len(allowed) == 0 {
		return nil, nil
	}
	requested := make(map[string]struct{}, len(allowed))
	for _, name := range allowed {
		requested[name] = struct{}{}
	}
	targets := make(map[string]callTarget, len(allowed))
	for _, symbol := range symbols {
		if symbol.Kind != "function" || symbol.Owner != "" || !symbol.Bindable {
			continue
		}
		name := symbol.PackagePath + "." + symbol.Name
		_, selected := requested[name]
		if !all && !selected {
			continue
		}
		target, ok := prepareTarget(symbol.Function)
		if !ok {
			continue
		}
		if _, exists := targets[name]; exists {
			return nil, fmt.Errorf("ambiguous call target %q", name)
		}
		targets[name] = target
	}
	for _, name := range allowed {
		if _, ok := targets[name]; !ok {
			return nil, fmt.Errorf("unknown or unsupported call target %q", name)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &invoker{ctx: ctx, cancel: cancel, targets: targets, timeout: callTimeout}, nil
}

func (i *invoker) invoke(req request, caller context.Context) response {
	if i == nil {
		return callFailure("calls are disabled")
	}
	target, ok := i.targets[req.Symbol]
	if !ok {
		return callFailure("function is not allowed or supported")
	}
	ctx, cancel := context.WithTimeout(i.ctx, i.timeout)
	defer cancel()
	stop := context.AfterFunc(caller, cancel)
	defer stop()
	if ctx.Err() != nil {
		return callContextFailure(ctx)
	}
	if !callActive.CompareAndSwap(false, true) {
		return callFailure("busy")
	}
	replies := make(chan response, 1)
	go func() {
		reply := callFailure("function exited without returning")
		defer func() {
			callActive.Store(false)
			replies <- reply
		}()
		reply = target.execute(ctx, req.Args, req.Typed)
	}()
	select {
	case reply := <-replies:
		if ctx.Err() != nil {
			return callContextFailure(ctx)
		}
		return reply
	case <-ctx.Done():
		return callContextFailure(ctx)
	}
}

func callContextFailure(ctx context.Context) response {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return callFailure("call timed out")
	}
	return callFailure("call canceled")
}

func callFailure(message string) response {
	return response{Version: version, Error: message}
}

func (t callTarget) execute(ctx context.Context, raw json.RawMessage, typed bool) (reply response) {
	defer func() {
		if recover() != nil {
			reply = callFailure("function panicked")
		}
	}()
	args, err := t.decodeArgs(ctx, raw)
	if err != nil {
		return callFailure(err.Error())
	}
	if ctx.Err() != nil {
		return callContextFailure(ctx)
	}
	results := t.fn.Call(args)
	reply.Version = version
	budget := callBudget{left: maxResponse, fields: make(map[reflect.Type][]callField)}
	if t.hasError {
		last := results[len(results)-1]
		if !last.IsNil() {
			message := last.Interface().(error).Error()
			reply.Error = "function returned an error"
			reply.ErrorKind = "application"
			if typed {
				if !budget.string(message, false) {
					return callFailure("call response exceeds size limit")
				}
				reply.ApplicationMessage = message
			} else {
				if message != "" && len(message) <= maxResponse {
					if !budget.string(message, false) {
						return callFailure("call response exceeds size limit")
					}
					reply.Error += ": " + message
				}
				return reply
			}
		}
		results = results[:len(results)-1]
	}
	if ctx.Err() != nil {
		return callContextFailure(ctx)
	}
	if !budget.take(2 + uintptr(max(0, len(results)-1))) {
		return callFailure("call response exceeds size limit")
	}
	values := make([]any, len(results))
	for i, result := range results {
		if !budget.output(result, 0, false) {
			return callFailure("call response exceeds size limit")
		}
		values[i] = result.Interface()
	}
	body, err := json.Marshal(values)
	if err != nil {
		return callFailure("could not encode function results")
	}
	if len(body) > maxResponse {
		return callFailure("call response exceeds size limit")
	}
	reply.Results = body
	return reply
}

func (t callTarget) decodeArgs(ctx context.Context, raw json.RawMessage) ([]reflect.Value, error) {
	var input []json.RawMessage
	if err := json.Unmarshal(raw, &input); err != nil || input == nil {
		return nil, errors.New("arguments must be a JSON array")
	}
	if len(input) != len(t.args) {
		return nil, fmt.Errorf("expected %d arguments, got %d", len(t.args), len(input))
	}
	values := make([]reflect.Value, 0, t.fn.Type().NumIn())
	if t.hasContext {
		values = append(values, reflect.ValueOf(ctx))
	}
	budget := callBudget{left: maxResponse, fields: make(map[reflect.Type][]callField)}
	for i, argument := range t.args {
		if !budget.argument(argument, input[i]) {
			return nil, errors.New("call arguments exceed decode memory budget")
		}
		if bytes.Equal(bytes.TrimSpace(input[i]), []byte("null")) {
			switch argument.Kind() {
			case reflect.Pointer, reflect.Slice, reflect.Map:
			default:
				return nil, fmt.Errorf("argument %d cannot be null", i+1)
			}
		}
		value := reflect.New(argument)
		if err := json.Unmarshal(input[i], value.Interface()); err != nil {
			return nil, fmt.Errorf("argument %d does not match type %s", i+1, argument)
		}
		values = append(values, value.Elem())
	}
	return values, nil
}
