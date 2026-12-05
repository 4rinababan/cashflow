package whatsapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"cashflow-backend/internal/ai"
	"cashflow-backend/internal/ledger"
)

const (
	maxItemsPerMessage   = 5
	maxTurns             = 10
	maxTurnRunes         = 500
	maxModelReplyRunes   = 1000
	maxInputRunes        = 1000
	maxNoteRunes         = 200
	sessionTTL           = 30 * time.Minute
	undoWindow           = 15 * time.Minute
	defaultMinConfidence = 0.8
	intentMaxTokens      = 2000
	intentTemperature    = 0.1
)

// Draft fields that can be missing, in the order they are asked about.
const (
	fieldAmount    = "amount"
	fieldDirection = "direction"
	fieldDate      = "date"
	fieldCategory  = "category"
	fieldAccount   = "account"
)

var fieldOrder = []string{fieldAmount, fieldDirection, fieldDate, fieldCategory, fieldAccount}

// Ledger is the slice of ledger.Service the engine uses. *ledger.Service
// satisfies it directly.
type Ledger interface {
	ListCategories(ctx context.Context, workspaceID string) ([]ledger.Category, error)
	ListAccounts(ctx context.Context, workspaceID string) ([]ledger.AccountBalance, error)
	CreateTransaction(ctx context.Context, workspaceID, createdByUserID string, in ledger.CreateTransactionInput) (ledger.Transaction, error)
	GetTransaction(ctx context.Context, workspaceID, id string) (ledger.Transaction, error)
	DeleteTransaction(ctx context.Context, workspaceID, id string) error
}

// Engine turns WhatsApp text into ledger transactions. The model only
// proposes an intent; every value it returns passes the deterministic guards
// in this file before anything is posted, and IDs (workspace, user, account,
// category) always come from the link and the workspace's own lists.
type Engine struct {
	chat          ai.Chat
	sessions      SessionStore
	ledger        Ledger
	minConfidence float64
	now           func() time.Time
}

// NewEngine builds an Engine. minConfidence outside (0, 1] falls back to 0.8
// so a bad config cannot make every model guess auto-post.
func NewEngine(chat ai.Chat, sessions SessionStore, l Ledger, minConfidence float64, now func() time.Time) *Engine {
	if !(minConfidence > 0 && minConfidence <= 1) {
		minConfidence = defaultMinConfidence
	}
	if now == nil {
		now = time.Now
	}
	return &Engine{chat: chat, sessions: sessions, ledger: l, minConfidence: minConfidence, now: now}
}

// IdempotencyKey derives the ledger idempotency key for item index of the
// message wamid: hex(sha256("wa:"+wamid+":"+index))[:64].
func IdempotencyKey(wamid string, index int) string {
	sum := sha256.Sum256([]byte("wa:" + wamid + ":" + strconv.Itoa(index)))
	return hex.EncodeToString(sum[:])[:64]
}

// HandleText processes one text message and returns the reply to send. An
// error means nothing should be sent and the message may be retried; posts
// are idempotent per (wamid, item), so a retry never double-posts.
func (e *Engine) HandleText(ctx context.Context, link Link, displayName string, msg InboundMessage) (string, error) {
	now := e.now()
	sess, err := e.sessions.Load(ctx, link.ID)
	if err != nil {
		return "", fmt.Errorf("load whatsapp session: %w", err)
	}
	sess.LinkID = link.ID
	resume := sess.Pending != nil && sess.Pending.PostingWAMID != "" && sess.Pending.PostingWAMID == msg.WAMID
	if !resume && sess.ExpiresAt.Before(now) {
		sess.History, sess.Pending, sess.LastTxIDs, sess.LastTxAt = nil, nil, nil, nil
	}

	t := &turn{
		e: e, link: link, name: displayName, msg: msg, now: now, sess: &sess, resume: resume,
		text: truncateRunes(strings.TrimSpace(msg.Body), maxInputRunes),
	}
	reply, err := t.run(ctx)
	if err != nil {
		return "", err
	}

	sess.History = append(sess.History,
		Turn{Role: "user", Text: truncateRunes(t.text, maxTurnRunes)},
		Turn{Role: "assistant", Text: truncateRunes(reply, maxTurnRunes)})
	if len(sess.History) > maxTurns {
		sess.History = append([]Turn(nil), sess.History[len(sess.History)-maxTurns:]...)
	}
	sess.ExpiresAt = now.Add(sessionTTL)
	if err := e.sessions.Save(ctx, sess); err != nil {
		return "", fmt.Errorf("save whatsapp session: %w", err)
	}
	return reply, nil
}

// turn is the state of handling one message.
type turn struct {
	e    *Engine
	link Link
	name string
	msg  InboundMessage
	text string
	now  time.Time
	sess *Session
	// resume is true when this message already started posting a draft and
	// failed part-way: the stored draft is posted again, without the AI.
	resume bool

	cats     []ledger.Category
	accounts []ledger.AccountBalance
	loaded   bool
	// amountRejected is set when the model gave an amount the guards refused
	// (e.g. over the cap); its own reply is then not used to ask again.
	amountRejected bool
}

func (t *turn) run(ctx context.Context) (string, error) {
	if t.resume {
		if err := t.loadLists(ctx); err != nil {
			return "", err
		}
		return t.post(ctx, t.sess.Pending)
	}
	switch shortcut(t.text) {
	case intentConfirm:
		return t.confirm(ctx)
	case intentReject:
		return t.reject(), nil
	case intentCancelLast:
		return t.cancelLast(ctx)
	}
	if t.text == "" {
		return replyDefaultTip, nil
	}
	if err := t.loadLists(ctx); err != nil {
		return "", err
	}

	resp, err := t.e.chat.Complete(ctx, ai.Request{Messages: t.messages(), MaxTokens: intentMaxTokens, Temperature: intentTemperature})
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		slog.Warn("whatsapp engine: ai unavailable", "error_class", errClass(err))
		return replyAIBusy(t.name), nil
	}
	mi, err := parseIntent(resp.Content)
	if err != nil {
		slog.Warn("whatsapp engine: ai output unparseable", "provider", resp.Provider)
		return replyAIBusy(t.name), nil
	}

	// A model-chosen confirm or cancel (non-literal wording) acts only with
	// enough confidence; otherwise the user is asked to be explicit.
	sure := mi.Confidence >= t.e.minConfidence
	switch mi.Intent {
	case intentConfirm:
		if sure {
			return t.confirm(ctx)
		}
		return t.askConfirmAgain(ctx)
	case intentReject:
		return t.reject(), nil
	case intentCancelLast:
		if sure {
			return t.cancelLast(ctx)
		}
		return replyTypeBatal(t.name), nil
	case intentCreate:
		return t.create(ctx, mi)
	case intentAnswer:
		if t.sess.Pending != nil {
			return t.answer(ctx, mi)
		}
		return t.create(ctx, mi)
	default:
		return smalltalk(mi.Reply), nil
	}
}

// shortcut maps the literal one-word replies handled before any AI call.
func shortcut(text string) string {
	w := strings.Trim(strings.ToLower(strings.TrimSpace(text)), ".!? ")
	switch w {
	case "ya", "iya", "y", "ok", "oke", "simpan":
		return intentConfirm
	case "tidak", "gak", "ga", "nggak", "jangan":
		return intentReject
	case "batal", "undo":
		return intentCancelLast
	}
	return ""
}

func smalltalk(modelReply string) string {
	if r := truncateRunes(strings.TrimSpace(modelReply), maxModelReplyRunes); r != "" {
		return r
	}
	return replyDefaultTip
}

// messages builds the chat request: trusted system prompt, stored history
// turns, then the current text (with the pending draft as labelled data).
func (t *turn) messages() []ai.Message {
	msgs := []ai.Message{{Role: "system", Text: intentSystemPrompt(t.now, t.name, t.cats, t.accounts)}}
	for _, h := range t.sess.History {
		if h.Role == "user" || h.Role == "assistant" {
			msgs = append(msgs, ai.Message{Role: h.Role, Text: h.Text})
		}
	}
	return append(msgs, ai.Message{Role: "user", Text: userMessage(t.text, t.sess.Pending)})
}

func (t *turn) loadLists(ctx context.Context) error {
	if t.loaded {
		return nil
	}
	cats, err := t.e.ledger.ListCategories(ctx, t.link.WorkspaceID)
	if err != nil {
		return fmt.Errorf("list categories: %w", err)
	}
	accounts, err := t.e.ledger.ListAccounts(ctx, t.link.WorkspaceID)
	if err != nil {
		return fmt.Errorf("list accounts: %w", err)
	}
	t.cats, t.accounts, t.loaded = cats, accounts, true
	return nil
}

func (t *turn) create(ctx context.Context, mi modelIntent) (string, error) {
	if len(mi.Items) == 0 {
		return smalltalk(mi.Reply), nil
	}
	items, capped := mi.Items, false
	if len(items) > maxItemsPerMessage {
		items, capped = items[:maxItemsPerMessage], true
	}
	p := &Pending{SourceWAMID: t.msg.WAMID}
	for _, m := range items {
		p.Items = append(p.Items, t.newDraftItem(m))
	}
	reply, err := t.decide(ctx, p, mi, true)
	if err != nil {
		return "", err
	}
	if capped {
		reply += replyCapNote
	}
	return reply, nil
}

func (t *turn) newDraftItem(m modelItem) DraftItem {
	it := DraftItem{
		Direction:  ledger.Direction(m.Direction),
		OccurredOn: m.OccurredOn,
		Category:   m.Category,
		Account:    m.Account,
		Note:       truncateRunes(m.Note, maxNoteRunes),
	}
	t.setAmount(&it, m)
	return it
}

// setAmount applies the model's amount if it passes the bounds, recording
// whether it appears in the current message.
func (t *turn) setAmount(it *DraftItem, m modelItem) {
	if !m.HasAmount {
		return
	}
	minor, ok := amountMinorFromIDR(m.AmountIDR)
	if !ok {
		t.amountRejected = true
		return
	}
	it.AmountMinor = minor
	it.AmountInText = AmountStated(t.text, minor)
}

// answer fills only the fields the pending draft is missing.
func (t *turn) answer(ctx context.Context, mi modelIntent) (string, error) {
	prev := t.sess.Pending
	p := &Pending{Items: append([]DraftItem(nil), prev.Items...), FromPhoto: prev.FromPhoto, SourceWAMID: prev.SourceWAMID}
	filled := false
	for i, m := range mapAnswer(p, mi.Items, t) {
		it := t.validate(p.Items[i])
		missing := map[string]bool{}
		for _, f := range it.Missing {
			missing[f] = true
		}
		if missing[fieldAmount] && m.HasAmount {
			before := it.AmountMinor
			t.setAmount(&it, m)
			filled = filled || it.AmountMinor != before
		}
		if missing[fieldDirection] && m.Direction != "" {
			it.Direction, filled = ledger.Direction(m.Direction), true
		}
		if (missing[fieldCategory] || missing[fieldDirection]) && m.Category != "" {
			it.Category, filled = m.Category, true
		}
		if missing[fieldDate] && m.OccurredOn != "" {
			it.OccurredOn, filled = m.OccurredOn, true
		}
		if missing[fieldAccount] && m.Account != "" {
			it.Account, filled = m.Account, true
		}
		p.Items[i] = it
	}
	// A draft already waiting for "ya" is never auto-posted by an answer.
	return t.decide(ctx, p, mi, filled && !prev.NeedsConfirm)
}

// mapAnswer pairs answer items with pending items: by position when the
// counts match; a single answer item goes to the only incomplete item.
func mapAnswer(p *Pending, items []modelItem, t *turn) map[int]modelItem {
	out := map[int]modelItem{}
	if len(items) == 1 && len(p.Items) > 1 {
		incomplete := -1
		for i, it := range p.Items {
			if len(t.validate(it).Missing) > 0 {
				if incomplete >= 0 {
					incomplete = -2
					break
				}
				incomplete = i
			}
		}
		if incomplete >= 0 {
			out[incomplete] = items[0]
			return out
		}
	}
	for i := 0; i < len(items) && i < len(p.Items); i++ {
		out[i] = items[i]
	}
	return out
}

// validate re-derives an item's Missing list and normalises the fields that
// pass (resolved category/account names, concrete ISO date).
func (t *turn) validate(it DraftItem) DraftItem {
	it.Missing = nil
	if it.AmountMinor <= 0 || it.AmountMinor > MaxAmountMinor {
		it.AmountMinor, it.AmountInText = 0, false
		it.Missing = append(it.Missing, fieldAmount)
	}
	if !it.Direction.Valid() {
		it.Direction = ""
		it.Missing = append(it.Missing, fieldDirection)
	}
	if d, err := ValidateOccurredOn(it.OccurredOn, t.now); err != nil {
		it.Missing = append(it.Missing, fieldDate)
	} else {
		it.OccurredOn = d.Format("2006-01-02")
	}
	if it.Direction.Valid() {
		if c, ok := MatchCategory(it.Category, it.Direction, t.cats); ok {
			it.Category = c.Name
		} else {
			it.Missing = append(it.Missing, fieldCategory)
		}
	}
	if a, ok := MatchAccount(it.Account, t.accounts, t.link.DefaultAccountID); ok {
		it.Account = a.Name
	} else {
		it.Missing = append(it.Missing, fieldAccount)
	}
	return it
}

// decide validates p and either posts it, stores it waiting for "ya", or
// stores it and asks for the first missing field.
func (t *turn) decide(ctx context.Context, p *Pending, mi modelIntent, allowAuto bool) (string, error) {
	allStated := true
	seen := map[string]bool{}
	for i := range p.Items {
		p.Items[i] = t.validate(p.Items[i])
		for _, f := range p.Items[i].Missing {
			seen[f] = true
		}
		allStated = allStated && p.Items[i].AmountInText
	}
	p.Missing = nil
	for _, f := range fieldOrder {
		if seen[f] {
			p.Missing = append(p.Missing, f)
		}
	}
	if len(p.Missing) > 0 {
		p.NeedsConfirm = false
		t.sess.Pending = p
		return t.askMissing(p, mi.Reply), nil
	}
	if allowAuto && !p.FromPhoto && mi.Confidence >= t.e.minConfidence && allStated {
		return t.post(ctx, p)
	}
	p.NeedsConfirm = true
	t.sess.Pending = p
	return replyConfirm(t.name, t.draftLines(p)), nil
}

func (t *turn) askMissing(p *Pending, modelReply string) string {
	switch p.Missing[0] {
	case fieldAmount:
		if r := truncateRunes(strings.TrimSpace(modelReply), maxModelReplyRunes); r != "" && !t.amountRejected {
			return r
		}
		return replyAskAmount(t.name)
	case fieldDirection:
		return replyAskDirection(t.name)
	case fieldDate:
		return replyAskDate(t.name)
	case fieldCategory:
		var kind ledger.Direction
		for _, it := range p.Items {
			if len(it.Missing) > 0 && it.Direction.Valid() {
				kind = it.Direction
				break
			}
		}
		return replyAskCategory(t.name, t.cats, kind)
	default:
		return replyAskAccount(t.name, t.accounts)
	}
}

func (t *turn) confirm(ctx context.Context) (string, error) {
	prev := t.sess.Pending
	if prev == nil || len(prev.Items) == 0 {
		return replyNothingPending(t.name), nil
	}
	if err := t.loadLists(ctx); err != nil {
		return "", err
	}
	p := *prev
	p.Items = append([]DraftItem(nil), prev.Items...)
	for i := range p.Items {
		p.Items[i] = t.validate(p.Items[i])
		if len(p.Items[i].Missing) > 0 {
			// Something changed since the draft was built (or it was never
			// complete): ask again instead of posting.
			return t.decide(ctx, &p, modelIntent{}, false)
		}
	}
	return t.post(ctx, &p)
}

// askConfirmAgain re-sends the confirm question (or the missing-field
// question) for the pending draft without posting it.
func (t *turn) askConfirmAgain(ctx context.Context) (string, error) {
	prev := t.sess.Pending
	if prev == nil || len(prev.Items) == 0 {
		return replyNothingPending(t.name), nil
	}
	p := *prev
	p.Items = append([]DraftItem(nil), prev.Items...)
	return t.decide(ctx, &p, modelIntent{}, false)
}

func (t *turn) reject() string {
	t.sess.Pending = nil
	return replyDropped
}

// post creates every item. A key that already exists returns the original
// transaction (idempotent replay), which counts as success. Before the first
// create the draft is saved with PostingWAMID, and each posted transaction
// is added to LastTxIDs as it goes; on a failure that state is saved, so a
// retry resumes from the stored draft and "batal" can undo a partial post.
func (t *turn) post(ctx context.Context, p *Pending) (string, error) {
	wamid := p.SourceWAMID
	if wamid == "" {
		wamid = t.msg.WAMID
	}
	var inputs []ledger.CreateTransactionInput
	for i, it := range p.Items {
		cat, okCat := MatchCategory(it.Category, it.Direction, t.cats)
		acc, okAcc := MatchAccount(it.Account, t.accounts, t.link.DefaultAccountID)
		occurred, errDate := ValidateOccurredOn(it.OccurredOn, t.now)
		if !okCat || !okAcc || errDate != nil || !it.Direction.Valid() || it.AmountMinor <= 0 || it.AmountMinor > MaxAmountMinor {
			return "", fmt.Errorf("whatsapp draft item %d failed validation at post time", i)
		}
		inputs = append(inputs, ledger.CreateTransactionInput{
			AccountID:      acc.ID,
			CategoryID:     cat.ID,
			Direction:      it.Direction,
			AmountMinor:    it.AmountMinor,
			Currency:       "IDR",
			OccurredAt:     occurred,
			Note:           it.Note,
			IdempotencyKey: IdempotencyKey(wamid, i),
			Source:         ledger.SourceWhatsApp,
			ReceiptPhotoID: it.ReceiptPhotoID,
		})
	}

	if p.PostingWAMID == "" {
		marked := *p
		marked.PostingWAMID = t.msg.WAMID
		p = &marked
		t.sess.LastTxIDs, t.sess.LastTxAt = nil, nil
	}
	t.sess.Pending = p
	if err := t.saveProgress(ctx); err != nil {
		return "", err
	}

	var lines []postedLine
	var seen []string
	for i, in := range inputs {
		tx, err := t.e.ledger.CreateTransaction(ctx, t.link.WorkspaceID, t.link.UserID, in)
		if err != nil {
			postErr := fmt.Errorf("post whatsapp item %d: %w", i, err)
			if saveErr := t.saveProgress(ctx); saveErr != nil {
				return "", errors.Join(postErr, saveErr)
			}
			return "", postErr
		}
		if tx.DeletedAt != nil || containsString(seen, tx.ID) {
			continue
		}
		seen = append(seen, tx.ID)
		lines = append(lines, t.txLine(tx))
		t.recordPosted(tx)
	}
	t.sess.Pending = nil
	if len(lines) == 0 {
		return replyAlreadyGone, nil
	}
	return replyPosted(t.name, lines), nil
}

// recordPosted adds tx to LastTxIDs (once) and keeps LastTxAt at the
// earliest creation time, never later than now.
func (t *turn) recordPosted(tx ledger.Transaction) {
	if !containsString(t.sess.LastTxIDs, tx.ID) {
		t.sess.LastTxIDs = append(t.sess.LastTxIDs, tx.ID)
	}
	at := t.now
	if !tx.CreatedAt.IsZero() && tx.CreatedAt.Before(at) {
		at = tx.CreatedAt
	}
	if t.sess.LastTxAt == nil || at.Before(*t.sess.LastTxAt) {
		t.sess.LastTxAt = &at
	}
}

// saveProgress persists the session mid-post (history is added only when
// the message completes).
func (t *turn) saveProgress(ctx context.Context) error {
	s := *t.sess
	s.ExpiresAt = t.now.Add(sessionTTL)
	if err := t.e.sessions.Save(ctx, s); err != nil {
		return fmt.Errorf("save whatsapp posting progress: %w", err)
	}
	return nil
}

// FailedPostReply is for the worker after the final failed attempt of
// message wamid. When that message was posting a draft, it clears the draft
// (keeping LastTxIDs so "batal" still works) and returns a reply listing
// what was recorded. It returns "" when the message was not posting
// anything, so the worker sends its own generic failure reply.
func (e *Engine) FailedPostReply(ctx context.Context, link Link, displayName, wamid string) (string, error) {
	sess, err := e.sessions.Load(ctx, link.ID)
	if err != nil {
		return "", fmt.Errorf("load whatsapp session: %w", err)
	}
	if wamid == "" || sess.Pending == nil || sess.Pending.PostingWAMID != wamid {
		return "", nil
	}
	t := &turn{e: e, link: link, name: displayName, now: e.now(), sess: &sess}
	var lines []postedLine
	if len(sess.LastTxIDs) > 0 {
		if err := t.loadLists(ctx); err != nil {
			return "", err
		}
		for _, id := range sess.LastTxIDs {
			tx, err := e.ledger.GetTransaction(ctx, link.WorkspaceID, id)
			if errors.Is(err, ledger.ErrNotFound) {
				continue
			}
			if err != nil {
				return "", fmt.Errorf("get posted transaction: %w", err)
			}
			if tx.DeletedAt == nil {
				lines = append(lines, t.txLine(tx))
			}
		}
	}
	sess.Pending = nil
	if err := e.sessions.Save(ctx, sess); err != nil {
		return "", fmt.Errorf("save whatsapp session: %w", err)
	}
	return replyPostFailed(displayName, lines), nil
}

// cancelLast deletes the last posted transactions, only within the undo
// window and only if every one was created via WhatsApp by this link's user.
func (t *turn) cancelLast(ctx context.Context) (string, error) {
	s := t.sess
	if len(s.LastTxIDs) == 0 || s.LastTxAt == nil || t.now.Sub(*s.LastTxAt) > undoWindow {
		return replyCannotUndo(t.name), nil
	}
	if err := t.loadLists(ctx); err != nil {
		return "", err
	}
	var txs []ledger.Transaction
	for _, id := range s.LastTxIDs {
		tx, err := t.e.ledger.GetTransaction(ctx, t.link.WorkspaceID, id)
		if errors.Is(err, ledger.ErrNotFound) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("get transaction for undo: %w", err)
		}
		if tx.DeletedAt != nil {
			continue
		}
		if tx.Source != ledger.SourceWhatsApp || tx.CreatedByUserID != t.link.UserID {
			return replyCannotUndo(t.name), nil
		}
		txs = append(txs, tx)
	}
	if len(txs) == 0 {
		return replyCannotUndo(t.name), nil
	}
	var lines []postedLine
	for _, tx := range txs {
		if err := t.e.ledger.DeleteTransaction(ctx, t.link.WorkspaceID, tx.ID); err != nil && !errors.Is(err, ledger.ErrNotFound) {
			return "", fmt.Errorf("delete transaction for undo: %w", err)
		}
		lines = append(lines, t.txLine(tx))
	}
	s.LastTxIDs, s.LastTxAt = nil, nil
	return replyUndone(lines), nil
}

// txLine describes a stored transaction using the workspace's names.
func (t *turn) txLine(tx ledger.Transaction) postedLine {
	l := postedLine{Direction: tx.Direction, AmountMinor: tx.AmountMinor, Date: tx.OccurredAt, Category: "-", Account: "-"}
	for _, c := range t.cats {
		if c.ID == tx.CategoryID {
			l.Category = c.Name
		}
	}
	for _, a := range t.accounts {
		if a.ID == tx.AccountID {
			l.Account = a.Name
		}
	}
	return l
}

// draftLines describes a validated, complete draft.
func (t *turn) draftLines(p *Pending) []postedLine {
	var lines []postedLine
	for _, it := range p.Items {
		d, _ := ValidateOccurredOn(it.OccurredOn, t.now)
		lines = append(lines, postedLine{Direction: it.Direction, Category: it.Category, AmountMinor: it.AmountMinor, Date: d, Account: it.Account})
	}
	return lines
}

func containsString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// errClass names an AI failure without its message (which could echo
// request data).
func errClass(err error) string {
	var se *ai.StatusError
	switch {
	case errors.As(err, &se):
		return "http_" + strconv.Itoa(se.Code)
	case errors.Is(err, ai.ErrNotConfigured):
		return "not_configured"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "other"
	}
}
