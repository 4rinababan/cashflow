package whatsapp

import (
	"strconv"
	"strings"
	"time"

	"cashflow-backend/internal/ledger"
)

// Reply copy. Anything that states a recorded fact is built here from the
// stored values; the model's own reply is only used for questions and
// smalltalk.

const (
	replyDropped     = "Oke, tidak jadi dicatat."
	replyDefaultTip  = "Saya bisa bantu mencatat pengeluaran/pemasukan. Contoh: *beli kopi 25rb kemarin* atau kirim foto struk."
	replyUndoHint    = "\nKetik *batal* dalam 15 menit untuk membatalkan."
	replyCapNote     = "\n(Maksimal 5 transaksi per pesan; sisanya tidak dicatat.)"
	replyAlreadyGone = "Transaksi itu sudah dibatalkan sebelumnya."
)

func replyNothingPending(n string) string {
	return "Tidak ada transaksi yang menunggu konfirmasi, " + n + "."
}

func replyCannotUndo(n string) string {
	return "Transaksi itu sudah lewat 15 menit. Ubah atau hapus lewat aplikasi ya, " + n + "."
}

func replyAIBusy(n string) string {
	return "Maaf " + n + ", AI sedang sibuk. Coba lagi sebentar atau catat lewat aplikasi."
}

func replyPhotoUnreadable(n string) string {
	return "Struknya kurang terbaca, " + n + ". Ketik saja, misal: *beli kopi 54500 kemarin*."
}

func replyPhotoBadFile(n string) string { return "Kirim foto struk (JPG/PNG) ya, " + n + "." }

func replyPhotoUnavailable(n string) string {
	return "Maaf " + n + ", foto belum bisa diproses. Coba lagi sebentar."
}

func replyTypeBatal(n string) string {
	return "Ketik *batal* untuk membatalkan transaksi terakhir, " + n + "."
}

// replyPostFailed tells the user a post failed for good, listing what was
// recorded before the failure.
func replyPostFailed(n string, posted []postedLine) string {
	if len(posted) == 0 {
		return "Maaf " + n + ", transaksi gagal dicatat. Coba lagi sebentar atau catat lewat aplikasi."
	}
	return joinLines("⚠️ Sebagian tercatat, "+n+":", posted) +
		"\nSisanya gagal dicatat, silakan catat lewat aplikasi." + replyUndoHint
}

func replyAskAmount(n string) string    { return "Berapa totalnya, " + n + "?" }
func replyAskDirection(n string) string { return "Ini pengeluaran atau pemasukan, " + n + "?" }
func replyAskDate(n string) string      { return "Tanggalnya kapan, " + n + "? Contoh: kemarin, 30 Nov." }

func replyAskCategory(n string, cats []ledger.Category, kind ledger.Direction) string {
	var names []string
	for _, c := range cats {
		if c.ArchivedAt == nil && (kind == "" || c.Kind == kind) {
			names = append(names, c.Name)
		}
	}
	return "Kategorinya apa, " + n + "? Pilihan: " + strings.Join(names, ", ") + "."
}

func replyAskAccount(n string, accounts []ledger.AccountBalance) string {
	var names []string
	for _, a := range accounts {
		if a.ArchivedAt == nil {
			names = append(names, a.Name)
		}
	}
	return "Pakai akun apa, " + n + "? Pilihan: " + strings.Join(names, ", ") + "."
}

// postedLine is one recorded or drafted transaction:
// "Pengeluaran Food Rp2.000, 30 Nov 2026, akun Kas."
type postedLine struct {
	Direction   ledger.Direction
	Category    string
	AmountMinor int64
	Date        time.Time
	Account     string
}

func (l postedLine) String() string {
	kind := "Pengeluaran"
	if l.Direction == ledger.DirectionIncome {
		kind = "Pemasukan"
	}
	return kind + " " + l.Category + " " + formatIDR(l.AmountMinor) + ", " + formatDateID(l.Date) + ", akun " + l.Account + "."
}

// joinLines puts a single line after the header on the same line, several
// lines one per row.
func joinLines(header string, lines []postedLine) string {
	if len(lines) == 1 {
		return header + " " + lines[0].String()
	}
	var b strings.Builder
	b.WriteString(header)
	for _, l := range lines {
		b.WriteString("\n- ")
		b.WriteString(l.String())
	}
	return b.String()
}

func replyPosted(n string, lines []postedLine) string {
	return joinLines("✅ Tercatat, "+n+":", lines) + replyUndoHint
}

func replyConfirm(n string, lines []postedLine) string {
	return confirmQuestion(n+", saya catat ini ya:", lines)
}

// replyConfirmPhoto is the confirm question for a receipt-photo draft.
func replyConfirmPhoto(merchant string, lines []postedLine) string {
	header := "Struk terbaca:"
	if merchant != "" {
		header = "Struk *" + merchant + "* terbaca:"
	}
	return confirmQuestion(header, lines)
}

func confirmQuestion(header string, lines []postedLine) string {
	var b strings.Builder
	b.WriteString(header)
	for _, l := range lines {
		b.WriteString("\n- ")
		b.WriteString(l.String())
	}
	b.WriteString("\nSimpan? (ya/tidak)")
	return b.String()
}

func replyUndone(lines []postedLine) string {
	return joinLines("↩️ Dibatalkan:", lines)
}

// formatIDR renders minor units as whole rupiah with dot grouping:
// 5450000 -> "Rp54.500". IDR is shown without decimals.
func formatIDR(minor int64) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	s := strconv.FormatInt(minor/100, 10)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte('.')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-Rp" + b.String()
	}
	return "Rp" + b.String()
}

var shortMonthsID = [...]string{"Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"}
var longMonthsID = [...]string{"Januari", "Februari", "Maret", "April", "Mei", "Juni", "Juli", "Agustus", "September", "Oktober", "November", "Desember"}
var weekdaysID = [...]string{"Minggu", "Senin", "Selasa", "Rabu", "Kamis", "Jumat", "Sabtu"}

// formatDateID renders t's Jakarta date as "2 Jan 2006" with Indonesian
// month abbreviations.
func formatDateID(t time.Time) string {
	j := t.In(Jakarta)
	return strconv.Itoa(j.Day()) + " " + shortMonthsID[j.Month()-1] + " " + strconv.Itoa(j.Year())
}

// formatLongDateID renders "Jumat, 4 Desember 2026".
func formatLongDateID(t time.Time) string {
	j := t.In(Jakarta)
	return weekdaysID[j.Weekday()] + ", " + strconv.Itoa(j.Day()) + " " + longMonthsID[j.Month()-1] + " " + strconv.Itoa(j.Year())
}

// truncateRunes cuts s to at most n runes.
func truncateRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}
