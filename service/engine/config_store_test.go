package engine

import (
	"sync"
	"testing"

	"HackerTeam/service/engine/config"
)

func TestConfigStoreReplaceAndSnapshot(t *testing.T) {
	var store configStore
	first := &config.Config{Model: config.Model{Model: "first"}}
	second := &config.Config{Model: config.Model{Model: "second"}}

	store.replace(first)
	if got := store.snapshot(); got != first {
		t.Fatalf("snapshot() = %p, want first %p", got, first)
	}

	store.replace(second)
	if got := store.snapshot(); got != second {
		t.Fatalf("snapshot() = %p, want second %p", got, second)
	}
	if first.Model.Model != "first" {
		t.Fatalf("previous snapshot was mutated: %q", first.Model.Model)
	}
}

func TestConfigStoreConcurrentReplaceAndSnapshot(t *testing.T) {
	var store configStore
	store.replace(&config.Config{Model: config.Model{Model: "a"}})

	const (
		readers    = 4
		iterations = 1000
	)
	start := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(readers + 1)
	for range readers {
		go func() {
			defer wg.Done()
			<-start
			for range iterations {
				got := store.snapshot()
				if got == nil {
					t.Error("snapshot() returned nil after initialization")
					return
				}
				if got.Model.Model != "a" && got.Model.Model != "b" {
					t.Errorf("snapshot() returned invalid generation %q", got.Model.Model)
					return
				}
			}
		}()
	}
	go func() {
		defer wg.Done()
		<-start
		for i := range iterations {
			name := "a"
			if i%2 == 0 {
				name = "b"
			}
			store.replace(&config.Config{Model: config.Model{Model: name}})
		}
	}()
	close(start)
	wg.Wait()
}
