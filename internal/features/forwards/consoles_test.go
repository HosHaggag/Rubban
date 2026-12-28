package forwards

import (
	"context"
	"testing"
)

// The console of a service the user already forwards goes through that forward. When its kubectl
// dies the console gets a kubectl of its own, and the user's forward stays listed and comes back on
// its local port by itself.
func TestAConsoleLeavesTheUsersOwnForwardAlone(t *testing.T) {
	f, spawner := fwdFixture(t, nil)
	s := fwdFast(f)
	id := f.Post("/api/forwards", map[string]any{"context": "dev", "namespace": "mq", "resource": "services", "name": "orders", "localPort": 15672, "remotePort": 15672}).Value["id"].(string)
	spawner.child(0).say("Forwarding from 127.0.0.1:15672 -> 15672\n")
	spec := Spec{Context: "dev", Namespace: "mq", Resource: "services", Name: "orders", RemotePort: 15672}
	opened, err := OpenEmbedded(f.B, context.Background(), ConsoleSpec{Spec: spec, Scheme: "http"})
	if err != nil || opened.ForwardID != id || spawner.count() != 1 {
		t.Fatalf("opened %+v, %v, %d kubectl runs", opened, err, spawner.count())
	}

	s.mu.Lock()
	s.backoff = nil // the user's forward waits its real second, so the console asks first
	entry := s.console[s.consoleKey(spec)]
	s.mu.Unlock()
	spawner.child(0).exit(1)
	answered := make(chan error, 1)
	go func() { _, err := s.target(context.Background(), entry, spec); answered <- err }()
	fwdWaitFor(t, "the console's own kubectl", func() bool { return spawner.count() == 2 })
	spawner.child(1).say("Forwarding from 127.0.0.1:41234 -> 15672\n")
	if err := <-answered; err != nil {
		t.Fatal(err)
	}
	if v := fwdItem(t, f, id); v["keep"] != true || v["retrying"] != true {
		t.Fatalf("the user's forward after the drop: %v", v)
	}
	fwdWaitFor(t, "the user's forward to come back", func() bool { return spawner.count() == 3 })
	if args := spawner.child(2).args; args[len(args)-2] != "15672:15672" {
		t.Fatalf("came back with %v", args)
	}
}
