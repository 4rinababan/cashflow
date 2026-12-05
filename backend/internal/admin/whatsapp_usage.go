package admin

import (
	"context"
	"sort"
)

// DayCount is the number of WhatsApp AI calls on one Asia/Jakarta day.
type DayCount struct {
	Day   string
	Count int
}

// ProviderCount is how many WhatsApp AI calls one provider handled.
type ProviderCount struct {
	Provider string
	Count    int
}

// WhatsAppUsage summarises ai_usage for the WhatsApp channel over the last 14
// Asia/Jakarta days. Providers are whatever strings the table holds.
type WhatsAppUsage struct {
	Days      []DayCount
	Providers []ProviderCount
	Failures  int
}

// WhatsAppUsage reads the last 14 days (today included) of WhatsApp ai_usage
// rows. An empty table yields a zero value, which the page renders as an
// empty state.
func (s *Service) WhatsAppUsage(ctx context.Context) (WhatsAppUsage, error) {
	rows, err := s.cashflow.Query(ctx, `
		SELECT to_char(created_at AT TIME ZONE 'Asia/Jakarta', 'YYYY-MM-DD') AS day,
		       provider, status, count(*)
		FROM ai_usage
		WHERE channel = 'whatsapp'
		  AND created_at >= (date_trunc('day', now() AT TIME ZONE 'Asia/Jakarta') - interval '13 days') AT TIME ZONE 'Asia/Jakarta'
		GROUP BY 1, 2, 3`)
	if err != nil {
		return WhatsAppUsage{}, err
	}
	defer rows.Close()
	var cells []usageCell
	for rows.Next() {
		var c usageCell
		if err := rows.Scan(&c.Day, &c.Provider, &c.Status, &c.Count); err != nil {
			return WhatsAppUsage{}, err
		}
		cells = append(cells, c)
	}
	if err := rows.Err(); err != nil {
		return WhatsAppUsage{}, err
	}
	return summariseUsage(cells), nil
}

type usageCell struct {
	Day, Provider, Status string
	Count                 int
}

func summariseUsage(cells []usageCell) WhatsAppUsage {
	var u WhatsAppUsage
	days := map[string]int{}
	providers := map[string]int{}
	for _, c := range cells {
		days[c.Day] += c.Count
		providers[c.Provider] += c.Count
		if c.Status == "failed" {
			u.Failures += c.Count
		}
	}
	for d, n := range days {
		u.Days = append(u.Days, DayCount{Day: d, Count: n})
	}
	sort.Slice(u.Days, func(i, j int) bool { return u.Days[i].Day > u.Days[j].Day })
	for p, n := range providers {
		u.Providers = append(u.Providers, ProviderCount{Provider: p, Count: n})
	}
	sort.Slice(u.Providers, func(i, j int) bool {
		if u.Providers[i].Count != u.Providers[j].Count {
			return u.Providers[i].Count > u.Providers[j].Count
		}
		return u.Providers[i].Provider < u.Providers[j].Provider
	})
	return u
}
