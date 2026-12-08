package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"time"

	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/policy"
)

func (q *Queue) SettingValue(ctx context.Context, key string) (string, error) {
	var val sql.NullString
	err := q.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) || !val.Valid {
		return "", nil
	}
	return val.String, err
}

func (q *Queue) LoadInboundPolicy(ctx context.Context) (policy.InboundPolicy, error) {
	var cors, proxies sql.NullString
	err := q.db.QueryRowContext(ctx, `SELECT (SELECT value FROM settings WHERE key=?),(SELECT value FROM settings WHERE key=?)`,
		policy.CORSOriginsKey, policy.ForwardedAllowIPsKey).Scan(&cors, &proxies)
	if err != nil {
		return policy.BuildInboundPolicy(nil, nil), err
	}
	var cPtr, pPtr *string
	if cors.Valid {
		s := cors.String
		cPtr = &s
	}
	if proxies.Valid {
		s := proxies.String
		pPtr = &s
	}
	return policy.BuildInboundPolicy(cPtr, pPtr), nil
}

func (q *Queue) ListSettings(ctx context.Context) ([]policy.SettingItem, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT key,value,updated_at FROM settings`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	stored := map[string]policy.SettingItem{}
	for rows.Next() {
		var k, v string
		var upd sql.NullString
		if err := rows.Scan(&k, &v, &upd); err != nil {
			return nil, err
		}
		var uPtr *string
		if upd.Valid && upd.String != "" {
			s := upd.String
			uPtr = &s
		}
		stored[k] = policy.SettingItem{Key: k, Value: v, UpdatedAt: uPtr}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	setDefault := func(k, v string) {
		if _, exists := stored[k]; !exists {
			stored[k] = policy.SettingItem{Key: k, Value: v}
		}
	}
	for k, v := range policy.PolicyDefaults {
		setDefault(k, v)
	}
	for k, v := range policy.BackupDefaults {
		setDefault(k, v)
	}
	setDefault(policy.FetchRetryKey, "3")
	setDefault(policy.FakeIPSettingKey, "")
	for k, v := range policy.ReadinessDefaults {
		setDefault(k, v)
	}
	if oci, ok := stored[policy.OCIRegistryRedirectsKey]; !ok || (oci.Value != "true" && oci.Value != "false") {
		stored[policy.OCIRegistryRedirectsKey] = policy.SettingItem{Key: policy.OCIRegistryRedirectsKey, Value: "false"}
	}
	keys := make([]string, 0, len(stored))
	for k := range stored {
		if policy.ReservedKeys[k] || policy.RemovedBackupKeys[k] {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]policy.SettingItem, 0, len(keys))
	for _, k := range keys {
		out = append(out, stored[k])
	}
	return out, nil
}

func (q *Queue) SaveSetting(ctx context.Context, key, value string) (policy.SettingItem, error) {
	if policy.RemovedBackupKeys[key] {
		return policy.SettingItem{}, policy.ErrRemovedSetting
	}
	if policy.ReservedKeys[key] {
		return policy.SettingItem{}, policy.ErrReservedSetting
	}
	norm, err := policy.NormalizeSettingValue(key, value)
	if err != nil {
		return policy.SettingItem{}, err
	}
	now := time.Now().Local().Format("2006-01-02T15:04:05.000000")
	err = q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO settings(key,value,updated_at) VALUES(?,?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated_at=excluded.updated_at`, key, norm, now)
		return err
	})
	if err != nil {
		return policy.SettingItem{}, err
	}
	return policy.SettingItem{Key: key, Value: norm, UpdatedAt: &now}, nil
}

func (q *Queue) DeleteSetting(ctx context.Context, key string) error {
	if policy.ReservedKeys[key] {
		return policy.ErrReservedSetting
	}
	return q.transaction(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key=?`, key)
		return err
	})
}
