package sqlite

import "context"

func (q *Queue) BrowserSettings(ctx context.Context) (baseURL, corsOrigins string, err error) {
	err = q.db.QueryRowContext(ctx, `SELECT coalesce((SELECT value FROM settings WHERE key='system.base_url'),''), coalesce((SELECT value FROM settings WHERE key='system.cors_origins'),'')`).Scan(&baseURL, &corsOrigins)
	return
}
