package ops

import (
	"context"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// answerGrace is how long past its deadline a connector call may take to
// return before the tool answers for it.
var answerGrace = 2 * time.Second

// inTime runs a connector call and answers for it when its context has
// ended and it has not returned within answerGrace: a server call can
// ignore its context, and the client then gives up with nothing said. in is
// the call's input, read for its idempotency key.
func inTime(ctx context.Context, o Op, in any, run func() (string, any, error)) (string, any, error) {
	type answer struct {
		summary string
		out     any
		err     error
	}
	done := make(chan answer, 1)
	go func() {
		summary, out, err := run()
		done <- answer{summary, out, err}
	}()
	select {
	case a := <-done:
		return a.summary, a.out, a.err
	case <-ctx.Done():
	}
	wait := answerGrace
	if o.waits {
		// A launch ended early still looks up what it started.
		wait += replayWait
	}
	grace := time.NewTimer(wait)
	defer grace.Stop()
	select {
	case a := <-done:
		return a.summary, a.out, a.err
	case <-grace.C:
	}
	said := o.Name + " was not answered in time: the server is still working on a call that did not stop at its deadline"
	key := reflect.Indirect(reflect.ValueOf(in)).FieldByName("IdempotencyKey")
	switch {
	case o.ReadOnly():
		said += "; it changed nothing, so call it again shortly"
	case key.IsValid() && key.String() != "":
		said += "; whether it took effect is unknown; repeat the call with idempotency_key " + key.String() + ", which does it at most once"
	default:
		said += "; whether it took effect is unknown, so check before calling it again: cloudfield_get_session shows a session's state"
	}
	return "", nil, &protocol.Error{Code: protocol.CodeUnavailable, Message: said}
}

// slowLimit is the limit cloudfield_get_session gives each read that can run
// long, such as a pull request lookup, which runs gh inside the session.
var slowLimit = 8 * time.Second

// limited is call under a limit of its own, answered for when it ignores
// that limit too; its late result is dropped.
func limited(call Call, limit time.Duration) Call {
	return func(parent context.Context, method string, params, out any) error {
		ctx, cancel := context.WithTimeout(parent, limit)
		// Cancelled here and not by the call: a call that has answered must
		// not race its own answer.
		defer cancel()
		into := reflect.New(reflect.TypeOf(out).Elem())
		done := make(chan error, 1)
		go func() { done <- call(ctx, method, params, into.Interface()) }()
		select {
		case err := <-done:
			if err == nil {
				reflect.ValueOf(out).Elem().Set(into.Elem())
			}
			return err
		case <-ctx.Done():
			if err := parent.Err(); err != nil {
				return err
			}
			return fmt.Errorf("%s was not answered in %s", method, limit)
		}
	}
}

// messageWait is how long cloudfield_message_session waits for a delivery
// before it answers accepted.
var messageWait = 10 * time.Second

// deliveryBound bounds a delivery the tool no longer waits for. Waking a
// sleeping session alone may take the scheduler's 3 minutes and the restore
// of its memory.
const deliveryBound = 6 * time.Minute

// deliveryKept is how long the error of a delivery that stored nothing is
// kept for the read by key.
const deliveryKept = 10 * time.Minute

// deliveriesMax caps the deliveries remembered, in flight and failed.
const deliveriesMax = 1024

// delivery is one run.inject call that outlives the tool call that made it.
type delivery struct {
	done chan struct{}
	res  protocol.RunRoomPostResult
	err  error
}

// deliveries are the deliveries in flight and, for deliveryKept after, the
// ones that failed, by member, session and idempotency key. A server restart
// forgets them, and ends them.
var deliveries = struct {
	sync.Mutex
	m map[string]*delivery
}{m: map[string]*delivery{}}

func deliveryID(member, run, key string) string { return member + "\x00" + run + "\x00" + key }

// deliver sends a message on a context the tool's deadline and the client's
// disconnect do not cancel, once for an id: a call for a delivery in flight
// joins it, and started is false. ended runs when a delivery this call
// started returns.
func deliver(ctx context.Context, act Call, id string, params protocol.RunInjectParams, ended func(protocol.RunRoomPostResult, error)) (d *delivery, started bool) {
	deliveries.Lock()
	defer deliveries.Unlock()
	if running := deliveries.m[id]; running != nil {
		select {
		case <-running.done:
		default:
			return running, false
		}
	}
	d = &delivery{done: make(chan struct{})}
	deliveries.m[id] = d
	go func() {
		detached, cancel := context.WithTimeout(context.WithoutCancel(ctx), deliveryBound)
		defer cancel()
		d.err = act(detached, protocol.MethodRunInject, params, &d.res)
		ended(d.res, d.err)
		close(d.done)
		forget := func() {
			deliveries.Lock()
			defer deliveries.Unlock()
			if deliveries.m[id] == d {
				delete(deliveries.m, id)
			}
		}
		if d.err == nil {
			forget()
			return
		}
		// Refused calls must not fill the memory: past the cap a failure is
		// not kept, and the read answers none for it.
		deliveries.Lock()
		full := len(deliveries.m) > deliveriesMax
		deliveries.Unlock()
		if full {
			forget()
			return
		}
		time.AfterFunc(deliveryKept, forget)
	}()
	return d, true
}

// delivering reports the delivery of id that is in flight, or that failed
// within deliveryKept: running is false then and err is its error.
func delivering(id string) (running bool, err error) {
	deliveries.Lock()
	d := deliveries.m[id]
	deliveries.Unlock()
	if d == nil {
		return false, nil
	}
	select {
	case <-d.done:
		return false, d.err
	default:
		return true, nil
	}
}
