package admin

import (
	"context"
)

// AIDay is one Asia/Jakarta day of AI calls across both channels.
type AIDay struct {
	Day      string
	App      int
	WhatsApp int
	Failed   int
}

// Total is every call that day, failures included.
func (d AIDay) Total() int { return d.App + d.WhatsApp }

// AIProvider is one provider/model's call count over the window.
type AIProvider struct {
	Provider string
	Calls    int
	Failed   int
}

// FailPercent is the share of failed calls, rounded down to a whole percent.
func (p AIProvider) FailPercent() int {
	if p.Calls == 0 {
		return 0
	}
	return p.Failed * 100 / p.Calls
}

// AIUser is one user's AI call count over the window.
type AIUser struct {
	UserID string
	Name   string
	Phone  string
	Calls  int
	Failed int
}

// MaskedPhone is the phone as the list pages show it.
func (u AIUser) MaskedPhone() string { return maskPhone(u.Phone) }

// AIOverview is the /admin/ai page: every AI call in ai_usage (receipt scans
// from the app and WhatsApp messages) over the last aiWindowDays days.
type AIOverview struct {
	Days      []AIDay // oldest first, zero-filled, today last
	Providers []AIProvider
	TopUsers  []AIUser
}

// Today is the last (current) day of the window.
func (o AIOverview) Today() AIDay {
	if len(o.Days) == 0 {
		return AIDay{}
	}
	return o.Days[len(o.Days)-1]
}

// Chart is the per-day total as a bar series.
func (o AIOverview) Chart() []SeriesPoint {
	points := make([]SeriesPoint, len(o.Days))
	for i, d := range o.Days {
		points[i] = SeriesPoint{Label: d.Day, Count: d.Total()}
	}
	return points
}

const aiWindowDays = 30
const aiTopUsers = 20

// AIOverview reads the last aiWindowDays Asia/Jakarta days of ai_usage.
func (s *Service) AIOverview(ctx context.Context) (AIOverview, error) {
	var o AIOverview

	rows, err := s.catetin.Query(ctx, `
		WITH days AS (
			SELECT generate_series(
				(now() AT TIME ZONE 'Asia/Jakarta')::date - ($1::int - 1),
				(now() AT TIME ZONE 'Asia/Jakarta')::date,
				interval '1 day')::date AS day
		)
		SELECT to_char(d.day, 'YYYY-MM-DD'),
		       count(a.id) FILTER (WHERE a.channel = 'app'),
		       count(a.id) FILTER (WHERE a.channel = 'whatsapp'),
		       count(a.id) FILTER (WHERE a.status = 'failed')
		FROM days d
		LEFT JOIN ai_usage a
		       ON a.created_at >= now() - make_interval(days => $1::int + 1)
		      AND (a.created_at AT TIME ZONE 'Asia/Jakarta')::date = d.day
		GROUP BY d.day
		ORDER BY d.day`, aiWindowDays)
	if err != nil {
		return o, err
	}
	for rows.Next() {
		var d AIDay
		if err := rows.Scan(&d.Day, &d.App, &d.WhatsApp, &d.Failed); err != nil {
			rows.Close()
			return o, err
		}
		o.Days = append(o.Days, d)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return o, err
	}

	rows, err = s.catetin.Query(ctx, `
		SELECT provider, count(*), count(*) FILTER (WHERE status = 'failed')
		FROM ai_usage
		WHERE created_at >= now() - make_interval(days => $1::int)
		GROUP BY provider
		ORDER BY 2 DESC, 1`, aiWindowDays)
	if err != nil {
		return o, err
	}
	for rows.Next() {
		var p AIProvider
		if err := rows.Scan(&p.Provider, &p.Calls, &p.Failed); err != nil {
			rows.Close()
			return o, err
		}
		o.Providers = append(o.Providers, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return o, err
	}

	rows, err = s.catetin.Query(ctx, `
		SELECT u.id, u.display_name, u.phone_e164, count(*), count(*) FILTER (WHERE a.status = 'failed')
		FROM ai_usage a
		JOIN users u ON u.id = a.user_id
		WHERE a.created_at >= now() - make_interval(days => $1::int)
		GROUP BY u.id
		ORDER BY 4 DESC, u.display_name, u.id
		LIMIT $2`, aiWindowDays, aiTopUsers)
	if err != nil {
		return o, err
	}
	defer rows.Close()
	for rows.Next() {
		var u AIUser
		if err := rows.Scan(&u.UserID, &u.Name, &u.Phone, &u.Calls, &u.Failed); err != nil {
			return o, err
		}
		o.TopUsers = append(o.TopUsers, u)
	}
	return o, rows.Err()
}
