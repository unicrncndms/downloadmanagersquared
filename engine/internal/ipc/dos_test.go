package ipc

import (
	"bufio"
	"encoding/json"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// gate holds each "slow" call until released, and counts how many run at once.
type gate struct {
	release chan struct{}
	now     atomic.Int32
	peak    atomic.Int32
}

func (*gate) Connected(*Conn)    {}
func (*gate) Disconnected(*Conn) {}
func (g *gate) Call(_ *Conn, method string, _ json.RawMessage) (any, error) {
	if method != "slow" {
		return method, nil
	}
	n := g.now.Add(1)
	for p := g.peak.Load(); n > p && !g.peak.CompareAndSwap(p, n); p = g.peak.Load() {
	}
	<-g.release
	g.now.Add(-1)
	return "done", nil
}

func TestAClientRunsAtMostMaxInflightCallsAndPingStillAnswers(t *testing.T) {
	t.Parallel()
	g := &gate{release: make(chan struct{})}
	busy, busyServer := net.Pipe()
	go ServeConn(busyServer, g)
	t.Cleanup(func() { busy.Close() })
	busy.SetDeadline(time.Now().Add(20 * time.Second))
	go func() {
		for i := 1; i <= maxInflight+1; i++ {
			b, _ := json.Marshal(Request{ID: int64(i), Method: "slow"})
			busy.Write(append(b, '\n'))
		}
	}()
	for g.now.Load() < maxInflight {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // the 65th would have started by now if it could

	// Another client is not held up by it.
	other, otherServer := net.Pipe()
	go ServeConn(otherServer, g)
	t.Cleanup(func() { other.Close() })
	other.SetDeadline(time.Now().Add(5 * time.Second))
	other.Write([]byte(`{"id":1,"method":"ping"}` + "\n"))
	if resp := answer(t, bufio.NewReader(other)); resp.Result != "ping" {
		t.Fatalf("ping got %+v", resp)
	}
	if g.peak.Load() > maxInflight {
		t.Fatalf("%d calls ran at once, max %d", g.peak.Load(), maxInflight)
	}

	// Releasing them lets the queued 65th run: all 65 are answered.
	close(g.release)
	r := bufio.NewReader(busy)
	for range maxInflight + 1 {
		if resp := answer(t, r); resp.Result != "done" {
			t.Fatalf("got %+v", resp)
		}
	}
}

func TestMoreThanMaxQueuedLinesDropTheClient(t *testing.T) {
	t.Parallel()
	client, server := net.Pipe() // nobody reads client
	t.Cleanup(func() { client.Close() })
	c := NewConn(server)
	var err error
	n := 0
	for ; err == nil && n < 3*maxQueued; n++ {
		err = c.WriteRaw([]byte("x\n"))
	}
	if err == nil {
		t.Fatalf("%d lines queued for a client that reads nothing", n)
	}
	if n > 2*maxQueued { // the writer may hold a drained batch of its own
		t.Fatalf("dropped only after %d lines, max %d", n, maxQueued)
	}
	select {
	case <-c.done:
	default:
		t.Fatal("the client was not hung up on")
	}
}

func TestAClientThatNeverReadsIsClosedAfterTheWriteDeadlineAndOthersCarryOn(t *testing.T) {
	old := writeTimeout
	writeTimeout = 300 * time.Millisecond
	t.Cleanup(func() { writeTimeout = old })

	deaf, deafServer := net.Pipe()
	t.Cleanup(func() { deaf.Close() })
	dc := NewConn(deafServer)
	dc.WriteRaw([]byte("x\n"))

	c, r := served(t)
	c.Write([]byte(`{"id":1,"method":"ok"}` + "\n"))
	if resp := answer(t, r); resp.Result != "ok" {
		t.Fatalf("got %+v", resp)
	}
	select {
	case <-dc.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the client that reads nothing was not closed")
	}
	c.Write([]byte(`{"id":2,"method":"ok"}` + "\n"))
	if resp := answer(t, r); resp.ID != 2 {
		t.Fatalf("got %+v", resp)
	}
}

// 1000 clients at once: the engine stays responsive. There is no cap on clients
// (decision: each is one reader goroutine and one writer, and only the user can connect).
func TestAThousandClientsLeaveTheEngineResponsive(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	conns := make([]net.Conn, 1000)
	for i := range conns {
		cl, sv := net.Pipe()
		conns[i] = cl
		go ServeConn(sv, echo{})
	}
	t.Cleanup(func() {
		for _, c := range conns {
			c.Close()
		}
	})
	for _, c := range conns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.SetDeadline(time.Now().Add(20 * time.Second))
			c.Write([]byte(`{"id":1,"method":"ok"}` + "\n"))
			line, err := bufio.NewReader(c).ReadBytes('\n')
			if err != nil {
				t.Errorf("a client got no answer: %v", err)
				return
			}
			var resp response
			if json.Unmarshal(line, &resp) != nil || resp.Result != "ok" {
				t.Errorf("got %s", line)
			}
		}()
	}
	wg.Wait()
}
