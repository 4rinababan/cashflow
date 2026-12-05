package whatsapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

const (
	// processTimeout bounds the lookup and engine phase of one message; it
	// stays well under the 5-minute stale requeue so a slow message is never
	// handed to a second worker while the first still runs.
	processTimeout = 2 * time.Minute
	// finishTimeout bounds sending the reply and marking the row. It is
	// detached from shutdown so a computed reply is still delivered.
	finishTimeout = 15 * time.Second
	idleWait      = time.Second
	requeueEvery  = time.Minute
	staleAfter    = 5 * time.Minute
	purgeEvery    = time.Hour
	purgeAfter    = 30 * 24 * time.Hour
)

// sendBackoff is the wait before each send retry (3 retries after the first try).
var sendBackoff = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}

var daftarRe = regexp.MustCompile(`^(?i)daftar\s+(\d{6})$`)

// MarkFailed reasons: fixed classes, never message content.
const (
	reasonProcessing = "processing error"
	reasonEngine     = "engine failed after max attempts"
	reasonSend       = "reply send failed"
)

const (
	replyUnregistered    = "Nomor ini belum terdaftar di Cashflow. Hubungi admin."
	replyFinishVerify    = "Selesaikan verifikasi: kirim DAFTAR <kode> dari email Anda."
	replyCodeNotValid    = "Kode tidak berlaku. Minta admin mengirim ulang kode."
	replyUnsupportedKind = "Saat ini saya hanya bisa membaca teks dan foto struk."
)

func replyLinked(n string) string {
	return "Halo " + n + ", nomor ini sudah terhubung ke Cashflow. Coba kirim: *beli kopi 25rb*"
}

func replyWrongCode(remaining int) string {
	return fmt.Sprintf("Kode salah. Sisa percobaan: %d.", remaining)
}

func replyDailyLimit(n string) string {
	return "Batas harian tercapai, " + n + ". Lanjut besok atau catat lewat aplikasi."
}

func replyNotProcessed(n string) string {
	return "Maaf " + n + ", pesan ini belum bisa diproses. Coba lagi sebentar."
}

// Sender delivers a reply. *KirimdevClient satisfies it.
type Sender interface {
	SendText(ctx context.Context, toPhone, body, replyToWAMID string) error
}

// Worker drains the inbound queue: it resolves the sender's link, enforces
// the daily limits, runs the engine and sends the reply.
type Worker struct {
	inbound    InboundStore
	links      *LinkService
	users      UserLookup
	engine     *Engine
	sender     Sender
	usage      UsageStore
	textLimit  int
	photoLimit int
	now        func() time.Time
	// sleep waits between send retries and while idle; idle is the idle wait.
	// Both are replaced in tests.
	sleep func(ctx context.Context, d time.Duration) error
	idle  time.Duration
}

func NewWorker(inbound InboundStore, links *LinkService, users UserLookup, engine *Engine, sender Sender, usage UsageStore, textLimit, photoLimit int, now func() time.Time) *Worker {
	if now == nil {
		now = time.Now
	}
	return &Worker{
		inbound: inbound, links: links, users: users, engine: engine, sender: sender, usage: usage,
		textLimit: textLimit, photoLimit: photoLimit, now: now, sleep: sleepCtx, idle: idleWait,
	}
}

// Run processes messages one at a time until ctx is done. It requeues stale
// claims every minute and purges finished rows older than 30 days every
// hour (both also once at start).
func (w *Worker) Run(ctx context.Context) {
	var lastRequeue, lastPurge time.Time
	for ctx.Err() == nil {
		now := w.now()
		if lastRequeue.IsZero() || now.Sub(lastRequeue) >= requeueEvery {
			lastRequeue = now
			if n, err := w.inbound.RequeueStale(ctx, now.Add(-staleAfter)); err != nil {
				slog.Error("whatsapp worker: requeue stale failed", "error", err)
			} else if n > 0 {
				slog.Warn("whatsapp worker: requeued stale messages", "count", n)
			}
		}
		if lastPurge.IsZero() || now.Sub(lastPurge) >= purgeEvery {
			lastPurge = now
			if _, err := w.inbound.PurgeBefore(ctx, now.Add(-purgeAfter)); err != nil {
				slog.Error("whatsapp worker: purge failed", "error", err)
			}
		}

		m, ok, err := w.inbound.ClaimNext(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Error("whatsapp worker: claim failed", "error", err)
		}
		if err != nil || !ok {
			_ = w.sleep(ctx, w.idle)
			continue
		}
		if err := w.ProcessOne(ctx, m); err != nil {
			slog.Error("whatsapp worker: message processing failed", "wamid", m.WAMID, "error", err)
		}
	}
}

// outcome is what the decision phase produced for one message.
type outcome struct {
	reply string // empty: nothing to send
	// failed marks a final engine failure: the reply is the failure notice
	// and the row ends failed instead of done.
	failed bool
}

// ProcessOne handles a message exactly as ClaimNext returned it (spec §7.3)
// and always settles its row: done, failed, or back to pending for a retry.
func (w *Worker) ProcessOne(ctx context.Context, m InboundMessage) error {
	procCtx, cancel := context.WithTimeout(ctx, processTimeout)
	out, err := w.decide(procCtx, m)
	cancel()

	finCtx, cancelFin := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
	defer cancelFin()
	if err != nil {
		return w.settle(m, w.inbound.MarkFailed(finCtx, m, reasonProcessing, true), err)
	}
	if out.reply != "" {
		if serr := w.send(finCtx, m, out.reply); serr != nil {
			// The engine already ran: never retry the message itself.
			return w.settle(m, w.inbound.MarkFailed(finCtx, m, reasonSend, false), fmt.Errorf("send reply: %w", serr))
		}
	}
	if out.failed {
		return w.settle(m, w.inbound.MarkFailed(finCtx, m, reasonEngine, false), nil)
	}
	return w.settle(m, w.inbound.MarkDone(finCtx, m), nil)
}

// settle combines the processing error with the result of marking the row.
// A lost claim means another worker owns the row now: the result is dropped.
func (w *Worker) settle(m InboundMessage, markErr, procErr error) error {
	if errors.Is(markErr, ErrClaimLost) {
		slog.Warn("whatsapp worker: claim lost, result discarded", "wamid", m.WAMID)
		return nil
	}
	return errors.Join(procErr, markErr)
}

// send tries the reply once plus one retry per sendBackoff entry.
func (w *Worker) send(ctx context.Context, m InboundMessage, body string) error {
	for i := 0; ; i++ {
		err := w.sender.SendText(ctx, m.FromPhone, body, m.WAMID)
		if err == nil {
			return nil
		}
		slog.Warn("whatsapp worker: send failed", "wamid", m.WAMID, "try", i+1, "error", err)
		if i >= len(sendBackoff) {
			return err
		}
		if serr := w.sleep(ctx, sendBackoff[i]); serr != nil {
			return err
		}
	}
}

// decide resolves the sender and produces the reply. An error means nothing
// was answered and the message should be retried.
func (w *Worker) decide(ctx context.Context, m InboundMessage) (outcome, error) {
	phone, err := NormalizePhone(m.FromPhone)
	if err != nil {
		slog.Warn("whatsapp worker: sender phone not valid, ignored", "wamid", m.WAMID)
		return outcome{}, nil
	}
	link, err := w.links.FindOpenByPhone(ctx, phone)
	if errors.Is(err, ErrNotFound) {
		return w.unregistered(ctx, phone)
	}
	if err != nil {
		return outcome{}, fmt.Errorf("find link: %w", err)
	}
	switch link.Status {
	case StatusPending:
		return w.pending(ctx, m, phone, link)
	case StatusActive:
		return w.active(ctx, m, link)
	default:
		return w.unregistered(ctx, phone)
	}
}

func (w *Worker) unregistered(ctx context.Context, phone string) (outcome, error) {
	ok, err := w.usage.ShouldReplyUnregistered(ctx, phone, w.now())
	if err != nil {
		return outcome{}, fmt.Errorf("unregistered reply slot: %w", err)
	}
	if !ok {
		return outcome{}, nil
	}
	return outcome{reply: replyUnregistered}, nil
}

// pending accepts only "DAFTAR <6 digits>"; no AI is involved.
func (w *Worker) pending(ctx context.Context, m InboundMessage, phone string, link Link) (outcome, error) {
	if m.Kind != KindText {
		return outcome{reply: replyFinishVerify}, nil
	}
	match := daftarRe.FindStringSubmatch(strings.TrimSpace(m.Body))
	if match == nil {
		return outcome{reply: replyFinishVerify}, nil
	}
	// Looked up first: once Verify activates the link a retry would no
	// longer see it pending.
	u, err := w.users.GetByID(ctx, link.UserID)
	if err != nil {
		return outcome{}, fmt.Errorf("get link user: %w", err)
	}
	_, err = w.links.Verify(ctx, phone, match[1])
	switch {
	case err == nil:
		slog.Info("whatsapp worker: link verified", "link_id", link.ID, "phone", maskPhone(phone))
		return outcome{reply: replyLinked(u.DisplayName)}, nil
	case errors.Is(err, ErrCodeInvalid):
		return w.wrongCode(ctx, phone)
	case errors.Is(err, ErrCodeExpired), errors.Is(err, ErrCodeLocked):
		return outcome{reply: replyCodeNotValid}, nil
	default:
		return outcome{}, fmt.Errorf("verify code: %w", err)
	}
}

// wrongCode reports the attempts left, read back after the failed Verify
// counted this one.
func (w *Worker) wrongCode(ctx context.Context, phone string) (outcome, error) {
	l, err := w.links.FindOpenByPhone(ctx, phone)
	if errors.Is(err, ErrNotFound) || (err == nil && l.Status != StatusPending) {
		return outcome{reply: replyCodeNotValid}, nil
	}
	if err != nil {
		return outcome{}, fmt.Errorf("re-read link: %w", err)
	}
	return outcome{reply: replyWrongCode(max(0, maxCodeAttempts-l.VerifyAttempts))}, nil
}

func (w *Worker) active(ctx context.Context, m InboundMessage, link Link) (outcome, error) {
	u, err := w.users.GetByID(ctx, link.UserID)
	if err != nil {
		return outcome{}, fmt.Errorf("get link user: %w", err)
	}
	name := u.DisplayName

	var kind string
	var limit int
	switch m.Kind {
	case KindText:
		kind, limit = usageKindText, w.textLimit
	case KindImage:
		kind, limit = usageKindPhoto, w.photoLimit
	default:
		return outcome{reply: replyUnsupportedKind}, nil
	}
	used, err := w.usage.Count(ctx, link.UserID, usageChannel, kind, Today(w.now()))
	if err != nil {
		return outcome{}, fmt.Errorf("count usage: %w", err)
	}
	if used >= limit {
		return outcome{reply: replyDailyLimit(name)}, nil
	}

	engCtx, probe := withProviderProbe(ctx)
	var reply string
	if m.Kind == KindText {
		reply, err = w.engine.HandleText(engCtx, link, name, m)
	} else {
		reply, err = w.engine.HandleImage(engCtx, link, name, m)
	}
	if err != nil {
		// Shutdown (not our own deadline): requeue quietly, record nothing.
		if errors.Is(ctx.Err(), context.Canceled) || m.Attempts < maxAttempts {
			return outcome{}, fmt.Errorf("engine: %w", err)
		}
		slog.Error("whatsapp worker: engine failed on final attempt", "wamid", m.WAMID, "error", err)
		w.record(ctx, link.UserID, kind, probe, true)
		notice, ferr := w.engine.FailedPostReply(ctx, link, name, m.WAMID)
		if ferr != nil {
			slog.Error("whatsapp worker: failed-post reply unavailable", "wamid", m.WAMID, "error", ferr)
		}
		if notice == "" {
			notice = replyNotProcessed(name)
		}
		return outcome{reply: notice, failed: true}, nil
	}
	w.record(ctx, link.UserID, kind, probe, false)
	return outcome{reply: reply}, nil
}

// record writes the message's ai_usage row. A write failure is logged, not
// returned: the engine already ran and must not run again for it.
func (w *Worker) record(ctx context.Context, userID, kind string, probe *providerProbe, engineFailed bool) {
	provider, aiFailed := probe.result()
	status := usageStatusOK
	if engineFailed || aiFailed {
		status = usageFailed
	}
	if err := w.usage.Record(ctx, userID, usageChannel, kind, provider, status); err != nil {
		slog.Error("whatsapp worker: record usage failed", "user_id", userID, "error", err)
	}
}
