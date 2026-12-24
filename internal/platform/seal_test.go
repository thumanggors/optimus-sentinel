package platform

import (
	"bytes"
	"runtime"
	"testing"
)

func TestSealRoundTrip(t *testing.T) {
	for _, plain := range [][]byte{nil, {}, []byte("x"), []byte("rahasia-webhook-123"), bytes.Repeat([]byte{0, 0xff}, 4096)} {
		sealed, err := Seal(plain)
		if err != nil {
			t.Fatalf("Seal(%d byte): %v", len(plain), err)
		}
		got, err := Unseal(sealed)
		if err != nil {
			t.Fatalf("Unseal(%d byte): %v", len(plain), err)
		}
		if !bytes.Equal(got, plain) {
			t.Errorf("Unseal(Seal(x)) berbeda untuk %d byte", len(plain))
		}
	}
}

func TestSealHidesPlainText(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("di Linux rahasia hanya dilindungi izin file")
	}
	plain := []byte("rahasia-webhook-123")
	sealed, err := Seal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, plain) {
		t.Fatal("hasil Seal masih memuat teks asli")
	}
	sealed[len(sealed)-1] ^= 1
	if got, err := Unseal(sealed); err == nil {
		t.Fatalf("data yang diubah diterima, %d byte", len(got))
	}
}

func TestSealDoesNotShareMemory(t *testing.T) {
	plain := []byte("abc")
	sealed, err := Seal(plain)
	if err != nil {
		t.Fatal(err)
	}
	plain[0] = 'z'
	got, err := Unseal(sealed)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "abc" {
		t.Errorf("got %q, want %q", got, "abc")
	}
}
