# 04 — Go primer for this project

You don't need to read a Go book to follow the code. You need
~15 concepts. Here they are, keyed to specific files and lines.

If you want a guided tour of the language, the [Go tour](https://go.dev/tour/)
covers everything in this doc more thoroughly. This is the
cheat-sheet version, focused on what shows up *here*.

## 1. Packages and main

Every Go file starts with `package <name>`. All four of our `.go`
files say `package main`. That makes them part of one binary, with
shared visibility.

`package main` is the special one: it must contain `func main()`,
and only `main` packages produce executables.

## 2. Imports

```go
import (
    "encoding/json"
    "log"
    "net/http"
    "sync"
    "time"
)
```

You import by path. The name you use in code is the last segment of
the path (`json`, `http`, `time`). Standard-library imports come first
by convention; third-party imports come after a blank line.

## 3. Structs

```go
type Track struct {
    ID       string  `json:"id"`
    Title    string  `json:"title"`
    Duration float64 `json:"duration"`

    FilePath string `json:"-"`
}
```

A struct is a record type. The backtick-quoted bit is a **struct tag**.
It's not part of the type — it's metadata other packages can read at
runtime via reflection.

`json:"-"` is read by `encoding/json` and means "ignore this field
when marshalling/unmarshalling JSON". Used here to keep `FilePath`
private from the wire.

**Capitalization is access control.** A field whose name starts with
a capital letter is "exported" (visible from outside the package).
Lower-case is private. `json.Marshal` can only see exported fields.

## 4. Functions and methods

```go
// Function:
func NewStation() *Station { ... }

// Method (note the `(s *Station)` receiver):
func (s *Station) Advance() Track { ... }
```

Methods are functions with a receiver bound in front. Calling looks
like `station.Advance()`. Inside, `s` refers to the station.

Two flavors:
- `(s Station)`  — value receiver. Method gets a copy. Mutations don't escape.
- `(s *Station)` — pointer receiver. Method can mutate the struct.

Almost always use pointer receivers. We do.

## 5. Pointers

```go
station := NewStation()   // station is *Station
broker := NewBroker(station)  // pass the pointer; both share state
```

`*T` is "pointer to T". `&x` makes a pointer to `x`. `*p` dereferences.

But `p.field` works whether `p` is a pointer or a value — Go
auto-dereferences when you use `.`. So you rarely need to write
`*p.field` explicitly.

## 6. Slices

```go
playlist := []Track{ ... }
playlist[0]
len(playlist)
(i + 1) % len(playlist)   // wrap-around for cycling
```

Slices are the everyday "list" type. Think Python's `list` or JS's
`Array`. Under the hood they're a view over an array.

## 7. Maps

```go
clients := make(map[chan []byte]bool)
clients[c] = true
delete(clients, c)
for c := range clients { ... }
```

Hash map. We use `map[chan T]bool` as a set — value doesn't matter,
only the key does.

## 8. Goroutines

```go
go broker.Run()
go streamer.Run()
```

`go f()` starts `f` in a separate goroutine and returns immediately.
A goroutine is a lightweight thread (a few KB of stack). You can have
hundreds of thousands.

**When `main()` returns, all goroutines die.** That's why our main
ends with `http.ListenAndServe(...)`, which blocks forever.

## 9. Channels

```go
ch := make(chan []byte, 32)   // buffered: 32 messages of slack
ch <- data                    // send
x := <-ch                     // receive
close(ch)                     // signal "no more sends coming"
for v := range ch { ... }     // iterate until close
```

A channel is a typed pipe between goroutines. The simplest, safest
way to communicate.

In this project:
- `streamer.clients[ch] = true` — each listener has a channel.
- `b.broadcast` — the broker's incoming queue.

## 10. select

```go
select {
case msg := <-ch:
    handle(msg)
case <-r.Context().Done():
    return
default:
    // none ready, fall through
}
```

`select` waits on multiple channels at once. Whichever is ready
first, that case runs. If multiple are ready, one is picked at
random. With `default`, the whole thing becomes non-blocking.

The non-blocking variant is what powers our slow-consumer policy in
`streamer.broadcast`:

```go
for c := range s.clients {
    select {
    case c <- chunk:
    default:
        // drop
    }
}
```

## 11. Mutexes

```go
type Station struct {
    mu sync.RWMutex
    ...
}

s.mu.Lock()      // exclusive
defer s.mu.Unlock()

s.mu.RLock()     // shared read
defer s.mu.RUnlock()
```

`RWMutex` allows many concurrent readers OR one writer. Use it when
reads vastly outnumber writes.

In this project, `Station` uses a mutex (because it has multiple
fields that need to change together atomically). `Streamer` and
`Broker` use mutexes for their client maps. We could have used
channel-based ownership instead, but for these small maps, a mutex
is more readable.

## 12. defer

```go
func (s *Streamer) HandleStream(w, r) {
    ch := make(chan []byte, 32)
    s.addListener(ch)
    defer s.removeListener(ch)
    ...
}
```

`defer` schedules a call for "when this function returns, by any
path". It's the most useful keyword in Go — used for cleanup,
unlocking, closing files. Like `try ... finally` but cleaner.

## 13. Interface satisfaction

```go
flusher, ok := w.(http.Flusher)
if !ok { return }
flusher.Flush()
```

This is a **type assertion**. We're saying "I think this
`http.ResponseWriter` also implements `http.Flusher`. Give me that
view of it."

`http.Flusher` is an interface:

```go
type Flusher interface { Flush() }
```

Any type with a `Flush()` method satisfies `Flusher` automatically.
No `implements` keyword. Go calls this "structural typing".

You don't declare what interfaces your type satisfies. The compiler
figures it out when you try to use it as one.

## 14. Errors

```go
n, err := f.Read(buf)
if err != nil {
    return err
}
```

Go has no exceptions. Functions that can fail return an `error` as
their last result. The convention is to check immediately.

Verbose? Yes. Predictable? Also yes. Error paths are visible in the
source, not hidden in invisible stack unwinding.

## 15. The packages used here

| Package | What it gives us |
|---|---|
| `net/http` | HTTP server, file server, router, Flusher |
| `encoding/json` | Marshal/unmarshal JSON, struct tags |
| `sync` | Mutex, RWMutex |
| `time` | Tickers, durations, timestamps |
| `os` | File I/O (`os.Open`) |
| `io` | `io.EOF` constant |
| `log` | The plain logger we use everywhere |
| `fmt` | `fmt.Fprintf` for writing the SSE format |

Most of the project is standard library. Two small dependencies are used
only for MP3 parsing:

| Package | What it gives us |
|---|---|
| `github.com/dhowden/tag` | ID3 title/artist metadata |
| `github.com/hajimehoshi/go-mp3` | Decoded MP3 length + sample rate for accurate duration |

That tradeoff keeps the learning code focused on HTTP streaming and
concurrency, while avoiding fragile hand-written MP3 duration parsing.

## Recommended reading order

For making sense of *this* codebase:

1. `main.go` — 30 lines. The wiring.
2. `station.go` — types first (`Track`, `NowPlaying`), then methods.
3. `broker.go` — pattern is similar to many WebSocket "hub" examples
   you'll find online.
4. `streamer.go` — the interesting one. The Run loop is the heart.

Don't try to grasp everything on first pass. Notice the shape, run
the behavior tests, then re-read with the patterns recognised.
