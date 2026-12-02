package main

import (
	"path/filepath"
	"testing"
	"time"
)

func TestReceipts(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r, err := NewReceipts(db)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r.Sent("m1", "1@s.whatsapp.net", now.Add(-20*time.Minute))
	r.Sent("m2", "2@s.whatsapp.net", now.Add(-20*time.Minute))
	r.Sent("m3", "3@s.whatsapp.net", now.Add(-20*time.Minute))
	r.Sent("m4", "3@s.whatsapp.net", now.Add(-time.Minute)) // too new to count as undelivered

	if n := r.undeliveredChats(now); n != 3 {
		t.Fatalf("undelivered %d, want 3", n)
	}
	// Read implies delivered; a second read (another group member) changes nothing; unknown ids are ignored.
	if got := r.Mark([]string{"m1", "x"}, "read", now); len(got) != 1 || got[0] != "m1" {
		t.Fatalf("mark read %v", got)
	}
	if got := r.Mark([]string{"m1"}, "read", now.Add(time.Second)); len(got) != 0 {
		t.Fatalf("second read changed %v", got)
	}
	r.Mark([]string{"m2"}, "delivered", now)
	if n := r.undeliveredChats(now); n != 1 {
		t.Fatalf("undelivered %d, want 1", n)
	}

	list, err := r.List("1@s.whatsapp.net", 10)
	if err != nil || len(list) != 1 || list[0].DeliveredAt == nil || list[0].ReadAt == nil || *list[0].ReadAt != now.UnixMilli() {
		t.Fatalf("list %+v %v", list, err)
	}
	if all, _ := r.List("", 2); len(all) != 2 || all[0].ID != "m4" {
		t.Fatalf("newest first, limit: %+v", all)
	}

	s := &Server{receipts: r}
	if code, out := call(t, s.routes(), "GET", "/receipts?chat=3@s.whatsapp.net", ""); code != 200 || len(out["receipts"].([]any)) != 2 {
		t.Fatalf("GET /receipts %d %v", code, out)
	}
	var nilR *Receipts
	nilR.Sent("a", "b", now) // tracking off must not panic
	if l, _ := nilR.List("", 5); len(l) != 0 {
		t.Fatal("nil list")
	}
}
