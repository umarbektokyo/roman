//go:build js && wasm

// Command romanwasm is the browser's full-resolution export (core/fullres),
// built to web/wasm/fullres.wasm. The page calls
//
//	romanFullRes(planJSON, recipeJSON, onChunk(Uint8Array), onProgress(frac, stage)) → Promise
//
// and romanFullResCancel(). The PNG arrives in chunks; the cells come from
// NASA's archive over the page's own connection.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"syscall/js"
	"time"

	"github.com/umarbektokyo/roman/core/fullres"
	"github.com/umarbektokyo/roman/core/pipeline"
	"github.com/umarbektokyo/roman/core/source"
)

// fetchTransport fetches with the page's fetch(), bypassing the browser's
// HTTP cache, and hands Go the whole body at once. Go's own wasm transport
// streams the body and goes through the cache; with hundreds of MB of
// range reads of the same files some of its reads never finished (Dec 2026).
type fetchTransport struct{}

func (fetchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ac := js.Global().Get("AbortController").New()
	headers := js.Global().Get("Object").New()
	for k, v := range req.Header {
		headers.Set(k, strings.Join(v, ", "))
	}
	opt := js.Global().Get("Object").New()
	opt.Set("method", req.Method)
	opt.Set("headers", headers)
	opt.Set("cache", "no-store")
	opt.Set("signal", ac.Get("signal"))
	type result struct {
		status int
		body   []byte
		err    error
	}
	done := make(chan result, 1)
	var then, fail js.Func
	then = js.FuncOf(func(_ js.Value, a []js.Value) any {
		resp := a[0]
		status := resp.Get("status").Int()
		var onBuf js.Func
		onBuf = js.FuncOf(func(_ js.Value, b []js.Value) any {
			arr := js.Global().Get("Uint8Array").New(b[0])
			body := make([]byte, arr.Get("length").Int())
			js.CopyBytesToGo(body, arr)
			done <- result{status: status, body: body}
			onBuf.Release()
			return nil
		})
		resp.Call("arrayBuffer").Call("then", onBuf, fail)
		return nil
	})
	fail = js.FuncOf(func(_ js.Value, a []js.Value) any {
		msg := "fetch failed"
		if len(a) > 0 && a[0].Truthy() {
			msg = a[0].Call("toString").String()
		}
		select {
		case done <- result{err: errors.New(msg)}:
		default:
		}
		return nil
	})
	js.Global().Call("fetch", req.URL.String(), opt).Call("then", then, fail)
	select {
	case r := <-done:
		then.Release() // after an abort they may still be called: kept then
		fail.Release()
		if r.err != nil {
			return nil, &netError{r.err}
		}
		return &http.Response{StatusCode: r.status, Status: http.StatusText(r.status), Header: http.Header{},
			Body: io.NopCloser(bytes.NewReader(r.body)), ContentLength: int64(len(r.body)), Request: req}, nil
	case <-req.Context().Done():
		ac.Call("abort")
		return nil, req.Context().Err()
	}
}

// netError marks a failed fetch as a network error, so RemoteFile tries again.
type netError struct{ error }

func (netError) Timeout() bool   { return false }
func (netError) Temporary() bool { return true }

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

func main() {
	debug.SetGCPercent(25) // a cell is hundreds of MB: collect early
	var mu sync.Mutex
	var cancel context.CancelFunc
	js.Global().Set("romanFullRes", js.FuncOf(func(_ js.Value, args []js.Value) any {
		planJSON, recipeJSON, onChunk, onProgress := args[0].String(), args[1].String(), args[2], args[3]
		return js.Global().Get("Promise").New(js.FuncOf(func(_ js.Value, pa []js.Value) any {
			resolve, reject := pa[0], pa[1]
			go func() {
				var plan fullres.Plan
				var par pipeline.Params
				if err := json.Unmarshal([]byte(planJSON), &plan); err != nil {
					reject.Invoke("bad plan: " + err.Error())
					return
				}
				if err := json.Unmarshal([]byte(recipeJSON), &par); err != nil {
					reject.Invoke("bad recipe: " + err.Error())
					return
				}
				ctx, c := context.WithCancel(context.Background())
				mu.Lock()
				cancel = c
				mu.Unlock()
				defer c()
				client := &http.Client{Transport: fetchTransport{}}
				load := func(_ context.Context, ref source.RemoteRef, p source.Progress) (source.Channel, source.CellGeom, error) {
					return source.ReadCoadd(source.NewRemoteFile(ref.URL, ref.Size, client), p)
				}
				out := bufio.NewWriterSize(writerFunc(func(b []byte) (int, error) {
					a := js.Global().Get("Uint8Array").New(len(b))
					js.CopyBytesToJS(a, b)
					onChunk.Invoke(a)
					return len(b), nil
				}), 4<<20)
				var last time.Time
				progress := func(f float64, stage string) {
					if time.Since(last) > 200*time.Millisecond || f >= 1 {
						last = time.Now()
						onProgress.Invoke(f, stage)
					}
				}
				err := fullres.Run(ctx, plan, par, load, out, progress)
				if err == nil {
					err = out.Flush()
				}
				if err != nil {
					reject.Invoke(err.Error())
					return
				}
				resolve.Invoke()
			}()
			return nil
		}))
	}))
	js.Global().Set("romanFullResCancel", js.FuncOf(func(js.Value, []js.Value) any {
		mu.Lock()
		defer mu.Unlock()
		if cancel != nil {
			cancel()
		}
		return nil
	}))
	// for debugging a stalled export from the console: what every goroutine is doing
	js.Global().Set("romanFullResStacks", js.FuncOf(func(js.Value, []js.Value) any {
		buf := make([]byte, 1<<20)
		return string(buf[:runtime.Stack(buf, true)])
	}))
	select {}
}
