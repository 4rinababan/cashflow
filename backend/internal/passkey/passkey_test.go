package passkey

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/fxamacker/cbor/v2"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"

	"catetin-backend/internal/auth"
	"catetin-backend/internal/users"
)

// ----- a software authenticator: ES256, "none" attestation -----

const (
	testRPID   = "catetin.online"
	testOrigin = "https://catetin.online"
)

var b64 = base64.RawURLEncoding

type softKey struct {
	priv      *ecdsa.PrivateKey
	credID    []byte
	userID    []byte
	signCount uint32
}

func newSoftKey(t *testing.T) *softKey {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &softKey{priv: priv, credID: id}
}

func authData(rpID string, flags byte, count uint32, attested []byte) []byte {
	h := sha256.Sum256([]byte(rpID))
	var buf bytes.Buffer
	buf.Write(h[:])
	buf.WriteByte(flags)
	_ = binary.Write(&buf, binary.BigEndian, count)
	buf.Write(attested)
	return buf.Bytes()
}

const (
	flagUP = 0x01
	flagUV = 0x04
	flagAT = 0x40
)

// register answers creation options the way a platform authenticator would.
func (k *softKey) register(t *testing.T, opts protocol.PublicKeyCredentialCreationOptions, origin string) []byte {
	t.Helper()
	switch id := opts.User.ID.(type) {
	case protocol.URLEncodedBase64:
		k.userID = id
	case []byte:
		k.userID = id
	default:
		t.Fatalf("user id type %T", opts.User.ID)
	}
	cdj, _ := json.Marshal(map[string]string{"type": "webauthn.create", "challenge": b64.EncodeToString(opts.Challenge), "origin": origin})
	x := k.priv.PublicKey.X.FillBytes(make([]byte, 32))
	y := k.priv.PublicKey.Y.FillBytes(make([]byte, 32))
	cose, err := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
	if err != nil {
		t.Fatal(err)
	}
	var att bytes.Buffer
	att.Write(make([]byte, 16)) // AAGUID
	_ = binary.Write(&att, binary.BigEndian, uint16(len(k.credID)))
	att.Write(k.credID)
	att.Write(cose)
	ao, err := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": authData(opts.RelyingParty.ID, flagUP|flagUV|flagAT, 0, att.Bytes())})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.credID), "rawId": b64.EncodeToString(k.credID), "type": "public-key",
		"response": map[string]string{"clientDataJSON": b64.EncodeToString(cdj), "attestationObject": b64.EncodeToString(ao)},
	})
	return body
}

// assert answers request options; userHandle is what the authenticator
// claims the account is.
func (k *softKey) assert(t *testing.T, opts protocol.PublicKeyCredentialRequestOptions, origin string, userHandle []byte) []byte {
	t.Helper()
	k.signCount++
	cdj, _ := json.Marshal(map[string]string{"type": "webauthn.get", "challenge": b64.EncodeToString(opts.Challenge), "origin": origin})
	ad := authData(testRPID, flagUP|flagUV, k.signCount, nil)
	digest := sha256.Sum256(cdj)
	signed := sha256.Sum256(append(append([]byte{}, ad...), digest[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, k.priv, signed[:])
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"id": b64.EncodeToString(k.credID), "rawId": b64.EncodeToString(k.credID), "type": "public-key",
		"response": map[string]string{
			"clientDataJSON": b64.EncodeToString(cdj), "authenticatorData": b64.EncodeToString(ad),
			"signature": b64.EncodeToString(sig), "userHandle": b64.EncodeToString(userHandle),
		},
	})
	return body
}

// ----- fakes -----

type memStore struct {
	creds      map[string]Credential
	ceremonies map[string]Ceremony
	seq        int
}

func newMemStore() *memStore {
	return &memStore{creds: map[string]Credential{}, ceremonies: map[string]Ceremony{}}
}

func (m *memStore) id(p string) string { m.seq++; return fmt.Sprintf("%s-%d", p, m.seq) }

func (m *memStore) ListByUser(_ context.Context, userID string) ([]Credential, error) {
	var out []Credential
	for _, c := range m.creds {
		if c.UserID == userID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memStore) GetByCredentialID(_ context.Context, raw []byte) (Credential, error) {
	for _, c := range m.creds {
		if bytes.Equal(c.CredentialID, raw) {
			return c, nil
		}
	}
	return Credential{}, ErrNotFound
}

func (m *memStore) Create(_ context.Context, c Credential) (Credential, error) {
	for _, e := range m.creds {
		if bytes.Equal(e.CredentialID, c.CredentialID) {
			return Credential{}, ErrDuplicate
		}
	}
	c.ID, c.CreatedAt = m.id("pk"), time.Now()
	m.creds[c.ID] = c
	return c, nil
}

func (m *memStore) UpdateAfterLogin(_ context.Context, id string, data webauthn.Credential, at time.Time) error {
	c, ok := m.creds[id]
	if !ok {
		return ErrNotFound
	}
	c.Data, c.LastUsedAt = data, &at
	m.creds[id] = c
	return nil
}

func (m *memStore) Delete(_ context.Context, userID, id string) error {
	if c, ok := m.creds[id]; !ok || c.UserID != userID {
		return ErrNotFound
	}
	delete(m.creds, id)
	return nil
}

func (m *memStore) CreateCeremony(_ context.Context, c Ceremony) (Ceremony, error) {
	c.ID = m.id("cer")
	m.ceremonies[c.ID] = c
	return c, nil
}

func (m *memStore) TakeCeremony(_ context.Context, id, kind string, now time.Time) (Ceremony, error) {
	c, ok := m.ceremonies[id]
	if !ok || c.Kind != kind || !now.Before(c.ExpiresAt) {
		return Ceremony{}, ErrCeremony
	}
	delete(m.ceremonies, id)
	return c, nil
}

type fakeUsers map[string]users.User

func (f fakeUsers) GetByID(_ context.Context, id string) (users.User, error) {
	if u, ok := f[id]; ok {
		return u, nil
	}
	return users.User{}, users.ErrNotFound
}

type fakeSessions struct{ issuedFor []string }

func (f *fakeSessions) IssueSessionFor(_ context.Context, userID string) (auth.AuthResult, error) {
	f.issuedFor = append(f.issuedFor, userID)
	return auth.AuthResult{User: users.User{ID: userID}, AccessToken: "access-" + userID}, nil
}

const (
	budiID = "11111111-1111-1111-1111-111111111111"
	siti   = "22222222-2222-2222-2222-222222222222"
)

type harness struct {
	svc      *Service
	store    *memStore
	sessions *fakeSessions
	now      *time.Time
}

func newHarness(t *testing.T) harness {
	t.Helper()
	now := time.Now()
	h := harness{store: newMemStore(), sessions: &fakeSessions{}, now: &now}
	us := fakeUsers{
		budiID: {ID: budiID, Phone: "+6281200000000", DisplayName: "Budi Santoso"},
		siti:   {ID: siti, Phone: "+6281200000001", DisplayName: "Siti"},
	}
	svc, err := NewService(Config{RPID: testRPID, Origins: []string{testOrigin}}, h.store, us, h.sessions, func() time.Time { return *h.now })
	if err != nil {
		t.Fatal(err)
	}
	h.svc = svc
	return h
}

func (h harness) registerKey(t *testing.T, userID string) *softKey {
	t.Helper()
	ctx := context.Background()
	cer, opts, err := h.svc.BeginRegistration(ctx, userID)
	if err != nil {
		t.Fatalf("BeginRegistration: %v", err)
	}
	if opts.AuthenticatorSelection.ResidentKey != protocol.ResidentKeyRequirementRequired {
		t.Fatalf("resident key = %q, want required (discoverable login needs it)", opts.AuthenticatorSelection.ResidentKey)
	}
	k := newSoftKey(t)
	if _, err := h.svc.FinishRegistration(ctx, userID, cer, "HP Budi", k.register(t, opts, testOrigin)); err != nil {
		t.Fatalf("FinishRegistration: %v", err)
	}
	return k
}

func (h harness) beginLogin(t *testing.T) (string, protocol.PublicKeyCredentialRequestOptions) {
	t.Helper()
	cer, opts, err := h.svc.BeginLogin(context.Background())
	if err != nil {
		t.Fatalf("BeginLogin: %v", err)
	}
	return cer, opts
}

// ----- tests -----

func TestPasskey_RegisterThenSignInIssuesASessionForThatAccount(t *testing.T) {
	h := newHarness(t)
	k := h.registerKey(t, budiID)

	cer, opts := h.beginLogin(t)
	res, err := h.svc.FinishLogin(context.Background(), cer, k.assert(t, opts, testOrigin, k.userID))
	if err != nil {
		t.Fatalf("FinishLogin: %v", err)
	}
	if res.User.ID != budiID || len(h.sessions.issuedFor) != 1 {
		t.Fatalf("session for %q (issued %v), want %s once", res.User.ID, h.sessions.issuedFor, budiID)
	}
	stored, _ := h.store.ListByUser(context.Background(), budiID)
	if len(stored) != 1 || stored[0].Name != "HP Budi" || stored[0].LastUsedAt == nil || stored[0].Data.Authenticator.SignCount != 1 {
		t.Fatalf("stored passkey = %+v", stored)
	}
}

func TestPasskey_ALoginCeremonyWorksOnce(t *testing.T) {
	h := newHarness(t)
	k := h.registerKey(t, budiID)
	cer, opts := h.beginLogin(t)
	resp := k.assert(t, opts, testOrigin, k.userID)
	if _, err := h.svc.FinishLogin(context.Background(), cer, resp); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.FinishLogin(context.Background(), cer, resp); !errors.Is(err, ErrCeremony) {
		t.Fatalf("replay = %v, want ErrCeremony", err)
	}
}

func TestPasskey_ExpiredCeremonyIsRejected(t *testing.T) {
	h := newHarness(t)
	k := h.registerKey(t, budiID)
	cer, opts := h.beginLogin(t)
	*h.now = h.now.Add(ceremonyTTL + time.Second)
	if _, err := h.svc.FinishLogin(context.Background(), cer, k.assert(t, opts, testOrigin, k.userID)); !errors.Is(err, ErrCeremony) {
		t.Fatalf("late finish = %v, want ErrCeremony", err)
	}
}

func TestPasskey_AuthenticatorClaimingAnotherAccountIsRejected(t *testing.T) {
	h := newHarness(t)
	k := h.registerKey(t, budiID)
	h.registerKey(t, siti)
	cer, opts := h.beginLogin(t)
	if _, err := h.svc.FinishLogin(context.Background(), cer, k.assert(t, opts, testOrigin, []byte(siti))); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("Budi's key claiming Siti = %v, want ErrInvalidResponse", err)
	}
	if len(h.sessions.issuedFor) != 0 {
		t.Fatalf("sessions issued: %v", h.sessions.issuedFor)
	}
}

func TestPasskey_SignatureFromAnotherKeyIsRejected(t *testing.T) {
	h := newHarness(t)
	k := h.registerKey(t, budiID)
	forged := newSoftKey(t)
	forged.credID, forged.userID = k.credID, k.userID // right id, wrong private key
	cer, opts := h.beginLogin(t)
	if _, err := h.svc.FinishLogin(context.Background(), cer, forged.assert(t, opts, testOrigin, forged.userID)); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("forged signature = %v, want ErrInvalidResponse", err)
	}
}

func TestPasskey_WrongOriginIsRejected(t *testing.T) {
	h := newHarness(t)
	k := h.registerKey(t, budiID)
	cer, opts := h.beginLogin(t)
	if _, err := h.svc.FinishLogin(context.Background(), cer, k.assert(t, opts, "https://evil.example", k.userID)); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("wrong origin = %v, want ErrInvalidResponse", err)
	}

	cer2, copts, err := h.svc.BeginRegistration(context.Background(), budiID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.FinishRegistration(context.Background(), budiID, cer2, "", newSoftKey(t).register(t, copts, "https://evil.example")); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("registration from wrong origin = %v, want ErrInvalidResponse", err)
	}
}

func TestPasskey_SignCounterGoingBackwardsIsRejected(t *testing.T) {
	h := newHarness(t)
	k := h.registerKey(t, budiID)
	cer, opts := h.beginLogin(t)
	k.signCount = 9
	if _, err := h.svc.FinishLogin(context.Background(), cer, k.assert(t, opts, testOrigin, k.userID)); err != nil { // count 10
		t.Fatal(err)
	}
	cer, opts = h.beginLogin(t)
	k.signCount = 3 // a clone with an older counter
	if _, err := h.svc.FinishLogin(context.Background(), cer, k.assert(t, opts, testOrigin, k.userID)); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("counter went back = %v, want ErrInvalidResponse", err)
	}
}

func TestPasskey_RegistrationCeremonyBelongsToItsUser(t *testing.T) {
	h := newHarness(t)
	cer, opts, err := h.svc.BeginRegistration(context.Background(), budiID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.FinishRegistration(context.Background(), siti, cer, "", newSoftKey(t).register(t, opts, testOrigin)); !errors.Is(err, ErrCeremony) {
		t.Fatalf("Siti finishing Budi's ceremony = %v, want ErrCeremony", err)
	}
	if got, _ := h.store.ListByUser(context.Background(), siti); len(got) != 0 {
		t.Fatalf("Siti got passkeys: %+v", got)
	}
}

func TestPasskey_LimitsAndValidation(t *testing.T) {
	h := newHarness(t)
	for i := 0; i < maxPerUser; i++ {
		h.store.creds[fmt.Sprintf("seed-%d", i)] = Credential{ID: fmt.Sprintf("seed-%d", i), UserID: budiID, CredentialID: []byte{byte(i)}}
	}
	if _, _, err := h.svc.BeginRegistration(context.Background(), budiID); !errors.Is(err, ErrTooMany) {
		t.Fatalf("BeginRegistration at the cap = %v, want ErrTooMany", err)
	}
	long := string(bytes.Repeat([]byte("a"), maxNameLen+1))
	if _, err := h.svc.FinishRegistration(context.Background(), siti, "x", long, nil); !errors.Is(err, ErrNameTooLong) {
		t.Fatalf("long name = %v, want ErrNameTooLong", err)
	}
	if _, err := h.svc.FinishLogin(context.Background(), "unknown", []byte(`{}`)); !errors.Is(err, ErrCeremony) {
		t.Fatalf("unknown ceremony = %v, want ErrCeremony", err)
	}
}

func TestPasskey_DeleteOnlyOwnPasskey(t *testing.T) {
	h := newHarness(t)
	h.registerKey(t, budiID)
	stored, _ := h.store.ListByUser(context.Background(), budiID)
	if err := h.svc.Delete(context.Background(), siti, stored[0].ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Siti deleting Budi's passkey = %v, want ErrNotFound", err)
	}
	if err := h.svc.Delete(context.Background(), budiID, stored[0].ID); err != nil {
		t.Fatal(err)
	}
}
