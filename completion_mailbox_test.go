package appdgo

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
)

func TestCompletionMailboxWaitsForSpaceAndPreservesOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runtime{mailbox: make(chan func(), 1)}
		var delivered []int
		firstPosted := make(chan bool, 1)
		secondPosted := make(chan bool, 1)
		go func() {
			firstPosted <- r.postCompletion(t.Context(), func() { delivered = append(delivered, 1) })
			secondPosted <- r.postCompletion(t.Context(), func() { delivered = append(delivered, 2) })
		}()
		if !<-firstPosted {
			t.Fatal("first completion was not queued")
		}
		synctest.Wait()
		select {
		case <-secondPosted:
			t.Fatal("post returned while the mailbox was full")
		default:
		}
		(<-r.mailbox)()
		if !<-secondPosted {
			t.Fatal("waiting completion was not queued after space became available")
		}
		(<-r.mailbox)()
		if !slices.Equal(delivered, []int{1, 2}) {
			t.Fatalf("completion order = %v, want [1 2]", delivered)
		}
	})
}

func TestCompletionMailboxShutdownReleasesBlockedPost(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &Runtime{mailbox: make(chan func(), 1)}
		r.mailbox <- func() {}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		posted := make(chan bool, 1)
		go func() {
			posted <- r.postCompletion(ctx, func() { t.Error("canceled completion ran") })
		}()
		synctest.Wait()
		select {
		case <-posted:
			t.Fatal("post returned before shutdown")
		default:
		}
		cancel()
		if <-posted {
			t.Fatal("post reported success despite shutdown and a full mailbox")
		}
		if len(r.mailbox) != 1 {
			t.Fatal("shutdown changed the buffered completion")
		}
	})
}
