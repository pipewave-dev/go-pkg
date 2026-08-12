package deviceRepo

import (
	"context"
	"time"

	"github.com/pipewave-dev/go-pkg/core/domain/entities"
	"github.com/pipewave-dev/go-pkg/pkg/observer"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

const fnUpsert = "deviceRepo.Upsert"

func (r *deviceRepo) Upsert(ctx context.Context, device entities.Device) (aErr aerror.AError) {
	var op observer.Operation
	ctx, op = r.obs.StartOperation(ctx, fnUpsert)
	defer op.Finish(aErr)

	now := time.Now()

	// user_id is overwritten on conflict on purpose: a shared browser that
	// logs out and back in as someone else re-registers the same FCM token,
	// and the token must change owner or the new user receives the previous
	// user's notifications.
	query := `
		INSERT INTO devices (token, user_id, platform, created_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $4)
		ON CONFLICT (token) DO UPDATE
		SET user_id = $2, platform = $3, last_seen_at = $4
	`

	_, err := r.pool.Exec(ctx, query, device.Token, device.UserID, device.Platform, now)
	if err != nil {
		aErr = aerror.New(ctx, aerror.ErrUnexpectedDatabase, err)
		return aErr
	}

	return nil
}
