package deviceRepo

import (
	"context"

	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	"github.com/pipewave-dev/go-pkg/pkg/observer"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

const fnGetByUser = "deviceRepo.GetByUser"

func (r *deviceRepo) GetByUser(ctx context.Context, userID string) (devices []entities.Device, aErr aerror.AError) {
	var op observer.Operation
	ctx, op = r.obs.StartOperation(ctx, fnGetByUser)
	defer op.Finish(aErr)

	query := `
		SELECT token, user_id, platform, created_at, last_seen_at
		FROM devices WHERE user_id = $1
	`

	rows, err := r.pool.Query(ctx, query, userID)
	if err != nil {
		aErr = aerror.New(ctx, aerror.ErrUnexpectedDatabase, err)
		return nil, aErr
	}
	defer rows.Close()

	// A user with no devices is normal, not RecordNotFound: callers treat an
	// empty slice as "nothing to push to".
	result := make([]entities.Device, 0)
	for rows.Next() {
		var d entities.Device
		if err := rows.Scan(&d.Token, &d.UserID, &d.Platform, &d.CreatedAt, &d.LastSeenAt); err != nil {
			aErr = aerror.New(ctx, aerror.ErrUnexpectedDatabase, err)
			return nil, aErr
		}
		result = append(result, d)
	}
	if err := rows.Err(); err != nil {
		aErr = aerror.New(ctx, aerror.ErrUnexpectedDatabase, err)
		return nil, aErr
	}

	return result, nil
}
