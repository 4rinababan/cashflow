package admin

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"catetin-backend/internal/users"
)

// Limits for a broadcast, shared with the database CHECKs (migration 0009).
const (
	maxTitleRunes    = 80
	maxBodyRunes     = 1000
	maxCTALabelRunes = 30
	maxCTAURLLen     = 500
	maxRecipients    = 500
	maxImageUpload   = 2 << 20 // 2 MiB as uploaded
	maxImageStored   = 2 << 20 // and after re-encoding
	maxImageSide     = 4096
)

// ErrBroadcastNotFound is an unknown or malformed broadcast id.
var ErrBroadcastNotFound = errors.New("broadcast not found")

// ErrAlreadySent is a send of a broadcast that was already sent.
var ErrAlreadySent = errors.New("broadcast already sent")

// inAppPath is a link inside the web/mobile app, e.g. "/app/laporan".
var inAppPath = regexp.MustCompile(`^/app(/[a-z0-9-]+)*/?$`)

// BroadcastForm is the raw admin form, kept to re-fill it after an error.
type BroadcastForm struct {
	Title, Body, CTALabel, CTAURL, Audience, Phones, ExpiresOn string
}

// BroadcastInput is a validated broadcast ready to store.
type BroadcastInput struct {
	Title, Body      string
	CTALabel, CTAURL string
	Audience         string // "all" or "selected"
	Phones           []string
	ExpiresAt        *time.Time
	Image            []byte
	ImageType        string
}

var jakarta = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Jakarta")
	if err != nil {
		return time.FixedZone("WIB", 7*3600)
	}
	return loc
}()

// ValidateBroadcast checks the form (and the already-normalised image) and
// returns either the input or a list of messages for the operator.
func ValidateBroadcast(f BroadcastForm, img []byte, imgType string, now time.Time) (BroadcastInput, []string) {
	var errs []string
	in := BroadcastInput{
		Title:     strings.TrimSpace(f.Title),
		Body:      strings.TrimSpace(strings.ReplaceAll(f.Body, "\r\n", "\n")),
		CTALabel:  strings.TrimSpace(f.CTALabel),
		CTAURL:    strings.TrimSpace(f.CTAURL),
		Audience:  f.Audience,
		Image:     img,
		ImageType: imgType,
	}
	if n := utf8.RuneCountInString(in.Title); n == 0 || n > maxTitleRunes || !utf8.ValidString(in.Title) {
		errs = append(errs, "Judul wajib diisi, maksimal 80 karakter.")
	}
	if n := utf8.RuneCountInString(in.Body); n == 0 || n > maxBodyRunes || !utf8.ValidString(in.Body) {
		errs = append(errs, "Isi wajib diisi, maksimal 1000 karakter.")
	}
	switch {
	case in.CTALabel == "" && in.CTAURL == "":
	case in.CTALabel == "" || in.CTAURL == "":
		errs = append(errs, "Tombol aksi butuh teks dan link sekaligus, atau kosongkan keduanya.")
	case utf8.RuneCountInString(in.CTALabel) > maxCTALabelRunes:
		errs = append(errs, "Teks tombol maksimal 30 karakter.")
	case !validCTAURL(in.CTAURL):
		errs = append(errs, "Link tombol harus https://… atau halaman app seperti /app/laporan.")
	}
	switch in.Audience {
	case "all":
	case "selected":
		phones, bad := parsePhones(f.Phones)
		switch {
		case len(bad) > 0:
			errs = append(errs, "Nomor HP tidak valid: "+strings.Join(bad, ", "))
		case len(phones) == 0:
			errs = append(errs, "Isi minimal satu nomor HP untuk target tertentu.")
		case len(phones) > maxRecipients:
			errs = append(errs, "Maksimal 500 nomor HP per broadcast.")
		}
		in.Phones = phones
	default:
		errs = append(errs, "Pilih target: semua pengguna atau pengguna tertentu.")
	}
	if s := strings.TrimSpace(f.ExpiresOn); s != "" {
		d, err := time.ParseInLocation("2006-01-02", s, jakarta)
		if err != nil {
			errs = append(errs, "Tanggal berakhir tidak valid.")
		} else {
			end := d.AddDate(0, 0, 1) // the end of that day, WIB
			if !end.After(now) {
				errs = append(errs, "Tanggal berakhir harus hari ini atau setelahnya.")
			}
			in.ExpiresAt = &end
		}
	}
	return in, errs
}

func validCTAURL(raw string) bool {
	if len(raw) > maxCTAURLLen {
		return false
	}
	if strings.HasPrefix(raw, "/") {
		return inAppPath.MatchString(raw)
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

// parsePhones splits on commas, semicolons and line breaks, normalises each
// number to E.164 and drops duplicates. Invalid entries are returned as-is.
func parsePhones(raw string) (phones, bad []string) {
	seen := map[string]bool{}
	for _, part := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' }) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		p, err := users.NormalizePhone(part)
		if err != nil {
			if len(bad) < 10 {
				bad = append(bad, part)
			}
			continue
		}
		if !seen[p] {
			seen[p] = true
			phones = append(phones, p)
		}
	}
	return phones, bad
}

// ErrBadImage is an upload that is not a JPEG/PNG within the size limits.
var ErrBadImage = errors.New("bad image")

// NormalizeImage decodes an uploaded JPEG or PNG and re-encodes it, which
// drops metadata (EXIF, GPS) and anything that is not image data. The
// dimensions are checked from the header before decoding, so a small file
// cannot claim a huge canvas.
func NormalizeImage(data []byte) ([]byte, string, error) {
	if len(data) == 0 || len(data) > maxImageUpload {
		return nil, "", ErrBadImage
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") ||
		cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxImageSide || cfg.Height > maxImageSide {
		return nil, "", ErrBadImage
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", ErrBadImage
	}
	var out bytes.Buffer
	ctype := "image/jpeg"
	if format == "png" {
		ctype = "image/png"
		err = (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, img)
	} else {
		err = jpeg.Encode(&out, img, &jpeg.Options{Quality: 85})
	}
	if err != nil || out.Len() > maxImageStored {
		return nil, "", ErrBadImage
	}
	return out.Bytes(), ctype, nil
}

// BroadcastSummary is one row of the broadcast list.
type BroadcastSummary struct {
	ID         string
	Title      string
	Audience   string
	Recipients int
	Status     string
	CreatedAt  time.Time
	SentAt     *time.Time
	ExpiresAt  *time.Time
	Reads      int
}

// BroadcastView is one broadcast for the preview page.
type BroadcastView struct {
	BroadcastSummary
	Body     string
	CTALabel string
	CTAURL   string
	HasImage bool
	Phones   []string
}

// MissingPhonesError lists target numbers that have no account.
type MissingPhonesError struct{ Phones []string }

func (e *MissingPhonesError) Error() string { return "unknown phones: " + strings.Join(e.Phones, ", ") }

// CreateBroadcast stores a draft. Every target phone must belong to an
// account; otherwise nothing is stored and a *MissingPhonesError is returned.
func (s *Service) CreateBroadcast(ctx context.Context, in BroadcastInput) (string, error) {
	var id string
	err := pgx.BeginFunc(ctx, s.catetin, func(tx pgx.Tx) error {
		var userIDs []string
		if in.Audience == "selected" {
			rows, err := tx.Query(ctx, `SELECT id, phone_e164 FROM users WHERE phone_e164 = ANY($1)`, in.Phones)
			if err != nil {
				return err
			}
			found := map[string]bool{}
			for rows.Next() {
				var uid, phone string
				if err := rows.Scan(&uid, &phone); err != nil {
					rows.Close()
					return err
				}
				found[phone] = true
				userIDs = append(userIDs, uid)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			var missing []string
			for _, p := range in.Phones {
				if !found[p] {
					missing = append(missing, p)
				}
			}
			if len(missing) > 0 {
				return &MissingPhonesError{Phones: missing}
			}
		}
		var img any
		var imgType, ctaLabel, ctaURL *string
		if len(in.Image) > 0 {
			img, imgType = in.Image, &in.ImageType
		}
		if in.CTAURL != "" {
			ctaLabel, ctaURL = &in.CTALabel, &in.CTAURL
		}
		if err := tx.QueryRow(ctx, `INSERT INTO broadcasts (title, body, image, image_type, cta_label, cta_url, audience, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
			in.Title, in.Body, img, imgType, ctaLabel, ctaURL, in.Audience, in.ExpiresAt).Scan(&id); err != nil {
			return err
		}
		if len(userIDs) > 0 {
			_, err := tx.Exec(ctx, `INSERT INTO broadcast_recipients (broadcast_id, user_id) SELECT $1, unnest($2::uuid[])`, id, userIDs)
			return err
		}
		return nil
	})
	return id, err
}

const broadcastSummaryColumns = `b.id, b.title, b.audience,
	(SELECT count(*) FROM broadcast_recipients r WHERE r.broadcast_id = b.id),
	b.status, b.created_at, b.sent_at, b.expires_at,
	(SELECT count(*) FROM broadcast_reads x WHERE x.broadcast_id = b.id)`

func scanSummary(row pgx.Row, extra ...any) (BroadcastSummary, error) {
	var b BroadcastSummary
	dest := append([]any{&b.ID, &b.Title, &b.Audience, &b.Recipients, &b.Status, &b.CreatedAt, &b.SentAt, &b.ExpiresAt, &b.Reads}, extra...)
	return b, row.Scan(dest...)
}

// ListBroadcasts returns the newest 100 broadcasts, drafts included.
func (s *Service) ListBroadcasts(ctx context.Context) ([]BroadcastSummary, error) {
	rows, err := s.catetin.Query(ctx, `SELECT `+broadcastSummaryColumns+` FROM broadcasts b ORDER BY b.created_at DESC, b.id LIMIT 100`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []BroadcastSummary
	for rows.Next() {
		b, err := scanSummary(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, b)
	}
	return list, rows.Err()
}

// GetBroadcast returns one broadcast with its target phones.
func (s *Service) GetBroadcast(ctx context.Context, id string) (BroadcastView, error) {
	if !uuidPattern.MatchString(id) {
		return BroadcastView{}, ErrBroadcastNotFound
	}
	var v BroadcastView
	sum, err := scanSummary(s.catetin.QueryRow(ctx, `SELECT `+broadcastSummaryColumns+`,
		b.body, COALESCE(b.cta_label, ''), COALESCE(b.cta_url, ''), b.image IS NOT NULL
		FROM broadcasts b WHERE b.id = $1`, id), &v.Body, &v.CTALabel, &v.CTAURL, &v.HasImage)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrBroadcastNotFound
	}
	if err != nil {
		return v, err
	}
	v.BroadcastSummary = sum
	rows, err := s.catetin.Query(ctx, `SELECT u.phone_e164 FROM broadcast_recipients r
		JOIN users u ON u.id = r.user_id WHERE r.broadcast_id = $1 ORDER BY u.phone_e164`, id)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return v, err
		}
		v.Phones = append(v.Phones, p)
	}
	return v, rows.Err()
}

// BroadcastImage returns any broadcast's image (drafts too, for the preview).
func (s *Service) BroadcastImage(ctx context.Context, id string) ([]byte, string, error) {
	if !uuidPattern.MatchString(id) {
		return nil, "", ErrBroadcastNotFound
	}
	var data []byte
	var ctype string
	err := s.catetin.QueryRow(ctx, `SELECT image, image_type FROM broadcasts WHERE id = $1 AND image IS NOT NULL`, id).Scan(&data, &ctype)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrBroadcastNotFound
	}
	return data, ctype, err
}

// SendBroadcast marks a draft sent. Users see it from then on.
func (s *Service) SendBroadcast(ctx context.Context, id string) error {
	if !uuidPattern.MatchString(id) {
		return ErrBroadcastNotFound
	}
	tag, err := s.catetin.Exec(ctx, `UPDATE broadcasts SET status = 'sent', sent_at = now() WHERE id = $1 AND status = 'draft'`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var exists bool
	if err := s.catetin.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM broadcasts WHERE id = $1)`, id).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return ErrAlreadySent
	}
	return ErrBroadcastNotFound
}

// DeleteBroadcast removes a broadcast (and its reads); users stop seeing it.
func (s *Service) DeleteBroadcast(ctx context.Context, id string) error {
	if !uuidPattern.MatchString(id) {
		return ErrBroadcastNotFound
	}
	tag, err := s.catetin.Exec(ctx, `DELETE FROM broadcasts WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrBroadcastNotFound
	}
	return nil
}
