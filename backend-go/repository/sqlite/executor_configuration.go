package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"reflect"

	"github.com/dalamudx/ReleaseTracker/backend-go/domain/executormgmt"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"github.com/dalamudx/ReleaseTracker/backend-go/usecase/identity"
)

func (q *Queue) executorConfigurationRead(ctx context.Context, token string, id int64) (fields, *runtimeconn.Material, error) {
	tx, err := q.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	if _, err = (identity.Access{Reader: sessionQueries{tx}, Key: []byte(q.jwtSecret)}).Read(ctx, token, true); err != nil {
		return nil, nil, err
	}
	config, err := executorSavedConfig(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, executormgmt.ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	ref := config["target_ref"].(fields)
	kind := str(config["runtime_type"])
	if kind == "ssh" || ref["mode"] == "helm_release" || config["invalid_config_error"] != nil {
		return config, nil, nil
	}
	m, err := q.runtimeMaterial(ctx, tx.QueryRowContext, config["runtime_connection_id"].(int64))
	if err != nil || m.Kind != kind {
		return config, nil, nil
	}
	return config, &m, nil
}

// ExecutorConfiguration never holds a transaction across the runtime read or returns stale privileged data.
func (q *Queue) ExecutorConfiguration(ctx context.Context, token string, id int64, read executormgmt.ImageRead) (fields, error) {
	before, material, err := q.executorConfigurationRead(ctx, token, id)
	if err != nil {
		return nil, err
	}
	images := fields{}
	if material != nil && read != nil {
		result, readErr := read(ctx, *material, before["target_ref"].(fields))
		after, current, err := q.executorConfigurationRead(ctx, token, id)
		if err != nil {
			return nil, err
		}
		if readErr == nil && result != nil && reflect.DeepEqual(before, after) && reflect.DeepEqual(material, current) {
			images = result
		}
		before = after
	}
	distinct := map[string]bool{}
	for _, image := range images {
		if value, ok := image.(string); ok && value != "" {
			distinct[value] = true
		}
	}
	before["current_image"] = nil
	if len(distinct) == 1 {
		for image := range distinct {
			before["current_image"] = image
		}
	}
	before["current_images"] = images
	return before, nil
}
