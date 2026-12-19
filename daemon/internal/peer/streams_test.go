// SPDX-License-Identifier: GPL-3.0-or-later

package peer

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/proto"
)

// TestStreamsAndMessages covers the hooks other components build on:
// features in Hello, extra streams and control-stream messages.
func TestStreamsAndMessages(t *testing.T) {
	got := make(chan *pb.Envelope, 1)
	b := newNodeWith(t, "Bob", false, func(o *Options) {
		o.Features = []string{"echo/1"}
		o.OnStream = func(_ identity.PeerID, first *pb.Envelope, st *quic.Stream) {
			// Echo the first frame back, then everything else.
			defer st.Close()
			if err := WriteFrame(st, first); err != nil {
				return
			}
			io.Copy(st, st)
		}
		o.OnMessage = func(_ identity.PeerID, env *pb.Envelope) { got <- env }
	})
	a := newNode(t, "Alice", false)
	if _, err := a.m.OpenStream(context.Background(), b.id.ID); err != ErrOffline {
		t.Fatalf("stream while offline: %v", err)
	}
	a.add(b)
	b.add(a)
	waitFor(t, "online", 10*time.Second, func() bool {
		return a.state(b).State == Online && b.state(a).State == Online
	})
	if !a.m.HasFeature(b.id.ID, "echo/1") || a.m.HasFeature(b.id.ID, "other") || b.m.HasFeature(a.id.ID, "echo/1") {
		t.Fatal("features")
	}
	if on := a.m.Online(); len(on) != 1 || on[0] != b.id.ID {
		t.Fatalf("online %v", on)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := a.m.OpenStream(ctx, b.id.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := &pb.Envelope{Msg: &pb.Envelope_FileListRequest{FileListRequest: &pb.FileListRequest{SinceRevision: 42}}}
	if err := WriteFrame(st, req); err != nil {
		t.Fatal(err)
	}
	st.Write([]byte("tail"))
	st.Close()
	st.SetReadDeadline(time.Now().Add(10 * time.Second))
	echo, err := ReadFrame(st)
	if err != nil || echo.GetFileListRequest().GetSinceRevision() != 42 {
		t.Fatalf("echo %v %v", echo, err)
	}
	rest, err := io.ReadAll(st)
	if err != nil || string(rest) != "tail" {
		t.Fatalf("rest %q %v", rest, err)
	}

	upd := &pb.Envelope{Msg: &pb.Envelope_FileListUpdate{FileListUpdate: &pb.FileListUpdate{Revision: 7}}}
	if err := a.m.Send(b.id.ID, upd); err != nil {
		t.Fatal(err)
	}
	select {
	case env := <-got:
		if env.GetFileListUpdate().GetRevision() != 7 {
			t.Fatalf("message %v", env)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("message not delivered")
	}

	// A stream to a peer without a handler is refused, not left hanging.
	st2, err := b.m.OpenStream(ctx, a.id.ID)
	if err != nil {
		t.Fatal(err)
	}
	WriteFrame(st2, req)
	st2.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := ReadFrame(st2); err == nil {
		t.Fatal("unhandled stream answered")
	}

	// Session events.
	sawStart := false
	for len(a.events) > 0 {
		if ev := <-a.events; ev.Kind == SessionStarted && ev.ID == b.id.ID {
			sawStart = true
		}
	}
	if !sawStart {
		t.Error("no SessionStarted event")
	}
	b.stop()
	waitFor(t, "SessionEnded", 10*time.Second, func() bool {
		for {
			select {
			case ev := <-a.events:
				if ev.Kind == SessionEnded && ev.ID == b.id.ID {
					return true
				}
			default:
				return false
			}
		}
	})
}

// TestHandlerPanics: a handler that panics on what a friend sent resets
// that stream, or closes that session, and the daemon carries on.
func TestHandlerPanics(t *testing.T) {
	b := newNodeWith(t, "Bob", false, func(o *Options) {
		o.OnStream = func(identity.PeerID, *pb.Envelope, *quic.Stream) { panic("stream boom") }
		o.OnMessage = func(identity.PeerID, *pb.Envelope) { panic("message boom") }
	})
	a := newNode(t, "Alice", false)
	a.add(b)
	b.add(a)
	online := func() bool { return a.state(b).State == Online && b.state(a).State == Online }
	waitFor(t, "online", 10*time.Second, online)
	first := a.state(b).ConnectedAt

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := a.m.OpenStream(ctx, b.id.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteFrame(st, &pb.Envelope{Msg: &pb.Envelope_FileListRequest{FileListRequest: &pb.FileListRequest{}}}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	st.SetReadDeadline(time.Now().Add(10 * time.Second))
	var serr *quic.StreamError
	if _, err := ReadFrame(st); !errors.As(err, &serr) || serr.ErrorCode != streamRefused {
		t.Fatalf("stream after a panic: %v", err)
	}
	if !online() {
		t.Fatal("a stream panic dropped the session")
	}

	upd := &pb.Envelope{Msg: &pb.Envelope_FileListUpdate{FileListUpdate: &pb.FileListUpdate{Revision: 7}}}
	if err := a.m.Send(b.id.ID, upd); err != nil {
		t.Fatal(err)
	}
	// Bob closes that session but keeps running: the friends reconnect.
	waitFor(t, "a new session", 30*time.Second, func() bool {
		return online() && a.state(b).ConnectedAt.After(first)
	})
}

// TestHelloFirst: a message sent to a session the friend dialed, between
// registering it and our Hello reply, waits for the Hello: the dialer
// must read Hello first, or it drops the connection.
func TestHelloFirst(t *testing.T) {
	a, b := newNode(t, "Alice", false), newNode(t, "Bob", false)
	var injected atomic.Int32
	for _, n := range []*node{a, b} {
		m := n.m
		hook := func(p identity.PeerID) {
			injected.Add(1)
			go m.Send(p, &pb.Envelope{Msg: &pb.Envelope_ProfileUpdate{ProfileUpdate: &pb.ProfileUpdate{
				DisplayName: "Renamed"}}})
			time.Sleep(100 * time.Millisecond) // let it try to go first
		}
		m.beforeHello.Store(&hook)
	}
	a.add(b)
	b.add(a)
	waitFor(t, "online", 10*time.Second, func() bool {
		return a.state(b).State == Online && b.state(a).State == Online
	})
	if injected.Load() == 0 {
		t.Fatal("no incoming connection went through the hook")
	}
	// The early message arrived, after the Hello.
	waitFor(t, "renamed", 10*time.Second, func() bool {
		return a.state(b).Name == "Renamed" || b.state(a).Name == "Renamed"
	})
}

// TestStopWaitsForStreamHandlers: Stop returns only after every OnStream
// call has, since callers close what handlers use (the database, the
// uploader) right after it.
func TestStopWaitsForStreamHandlers(t *testing.T) {
	entered := make(chan struct{})
	var finished atomic.Bool
	b := newNodeWith(t, "Bob", false, func(o *Options) {
		o.OnStream = func(_ identity.PeerID, _ *pb.Envelope, st *quic.Stream) {
			close(entered)
			io.Copy(io.Discard, st) // until Stop closes the connection
			time.Sleep(200 * time.Millisecond)
			finished.Store(true)
		}
	})
	a := newNode(t, "Alice", false)
	a.add(b)
	b.add(a)
	waitFor(t, "online", 10*time.Second, func() bool {
		return a.state(b).State == Online && b.state(a).State == Online
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := a.m.OpenStream(ctx, b.id.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := &pb.Envelope{Msg: &pb.Envelope_FileListRequest{FileListRequest: &pb.FileListRequest{}}}
	if err := WriteFrame(st, req); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("handler not called")
	}
	b.stop()
	if !finished.Load() {
		t.Fatal("Stop returned while a stream handler was still running")
	}
}
