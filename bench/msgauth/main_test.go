package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"testing"

	"layeh.com/radius"
	"layeh.com/radius/rfc2869"
)

func signatureVerifies(t *testing.T, raw, secret []byte) (present, valid bool) {
	t.Helper()
	pkt, err := radius.Parse(raw, secret)
	if err != nil {
		t.Fatalf("parse packet: %v", err)
	}
	sent, err := rfc2869.MessageAuthenticator_Lookup(pkt)
	if err != nil {
		return false, false
	}
	at := bytes.Index(raw, sent)
	zeroed := bytes.Clone(raw)
	clear(zeroed[at : at+md5.Size])
	mac := hmac.New(md5.New, secret)
	mac.Write(zeroed)
	return true, hmac.Equal(sent, mac.Sum(nil))
}

func TestAccessRequestVariants(t *testing.T) {
	secret := []byte("s3cret")
	cases := []struct {
		variant string
		present bool
		valid   bool
	}{
		{variant: "valid", present: true, valid: true},
		{variant: "corrupted", present: true, valid: false},
		{variant: "missing", present: false, valid: false},
	}
	for _, tc := range cases {
		t.Run(tc.variant, func(t *testing.T) {
			raw, err := accessRequest(tc.variant, "alice", "pw", secret)
			if err != nil {
				t.Fatalf("accessRequest: %v", err)
			}
			present, valid := signatureVerifies(t, raw, secret)
			if present != tc.present || valid != tc.valid {
				t.Fatalf("present=%v valid=%v, want present=%v valid=%v", present, valid, tc.present, tc.valid)
			}
		})
	}
}

func TestAccessRequestRejectsUnknownVariant(t *testing.T) {
	if _, err := accessRequest("other", "alice", "pw", []byte("s3cret")); err == nil {
		t.Fatal("want an error for an unknown variant")
	}
}
