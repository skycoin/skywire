//go:build js && wasm

package web

import "sync"

// editorQueue is typing for the line editor, which editorLoop hands to it in
// order on a goroutine of its own.
//
// The editor used to run on the JS callback that delivered the key, and Tab
// completion reads a directory. On a filesystem whose calls finish on a later
// JS callback (the page's jsfs) that read can never finish while the first
// callback is still running, so pressing Tab froze the page for good.
type editorQueue struct {
	mu     sync.Mutex
	items  []string
	wake   chan struct{}
	closed bool
}

func newEditorQueue() *editorQueue {
	return &editorQueue{wake: make(chan struct{}, 1)}
}

// push adds typing and never blocks, since it runs on the JS callback.
func (q *editorQueue) push(data string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.items = append(q.items, data)
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// next waits for typing and returns it, or false once the queue is closed.
func (q *editorQueue) next() (string, bool) {
	for {
		q.mu.Lock()
		if len(q.items) > 0 {
			data := q.items[0]
			q.items = q.items[1:]
			q.mu.Unlock()
			return data, true
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return "", false
		}
		<-q.wake
	}
}

func (q *editorQueue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.closed {
		q.closed = true
		close(q.wake)
	}
}

// editorInput gives typing to the line editor without running it here.
func (s *Session) editorInput(data string) {
	if s.typed == nil {
		s.Editor.Input(data)
		return
	}
	s.typed.push(data)
}

func (s *Session) editorLoop() {
	for {
		data, ok := s.typed.next()
		if !ok {
			return
		}
		s.Editor.Input(data)
	}
}
