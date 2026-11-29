package identity

import (
	"encoding/json"
	"testing"
	"time"
)

func TestMembershipEnvelopeSeal(t *testing.T) {
	root, _ := NewSoftKey()
	phone, _ := NewSoftKey()
	home := NewHome("h-casa", root.Public())
	m := Member{Type: "member", Home: "h-casa", User: "u-ana", Name: "Ana", Role: "member",
		Peer: PeerID(phone.Public()), PeerKey: phone.Public(), Category: "peer", Expires: time.Now().Add(time.Hour).Unix(), Serial: 1}
	sd, _ := Sign(root, m)
	if _, err := home.AddMember(sd); err != nil {
		t.Fatal(err)
	}
	// a phone can't sign its own membership
	fake, _ := Sign(phone, m)
	if _, err := home.AddMember(fake); err == nil {
		t.Fatal("self-signed membership accepted")
	}
	snd := &Sender{Home: home}
	e := Envelope{Type: "cmd", Seq: 1, TS: time.Now().Unix(), Body: json.RawMessage(`{"x":1}`)}
	e.SignWith(phone)
	if mm, err := snd.Check(e, time.Now()); err != nil || mm.Name != "Ana" {
		t.Fatal(mm, err)
	}
	if _, err := snd.Check(e, time.Now()); err != ErrReplay {
		t.Fatal("replay accepted", err)
	}
	e2 := e
	e2.Seq, e2.Body = 2, json.RawMessage(`{"x":2}`) // tampered: signature no longer matches
	if _, err := snd.Check(e2, time.Now()); err == nil {
		t.Fatal("tampered envelope accepted")
	}
	// revoke: the next message is refused
	rv, _ := Sign(root, Revocations{Type: "revocations", Home: "h-casa", Version: 1, Users: []string{"u-ana"}})
	home.SetRevocations(rv)
	e3 := Envelope{Type: "cmd", Seq: 3, TS: time.Now().Unix(), Body: json.RawMessage(`{}`)}
	e3.SignWith(phone)
	if _, err := snd.Check(e3, time.Now()); err == nil {
		t.Fatal("revoked user accepted")
	}
	// sealing to the phone
	s, _ := Seal(phone.Public(), []byte("localKey=abc"))
	priv, _ := phone.ECDH()
	if p, err := Unseal(priv, s); err != nil || string(p) != "localKey=abc" {
		t.Fatal(err)
	}
	other, _ := NewSoftKey()
	op, _ := other.ECDH()
	if _, err := Unseal(op, s); err == nil {
		t.Fatal("someone else opened it")
	}
	sk := NewSiteKey("site-casa-1")
	ss, _ := sk.Seal([]byte(`{"switch":{"on":true}}`))
	if p, err := sk.Open(ss); err != nil || string(p) != `{"switch":{"on":true}}` {
		t.Fatal(err)
	}
}
