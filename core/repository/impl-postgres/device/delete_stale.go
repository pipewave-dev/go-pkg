package deviceRepo

import (
	"context"
	"time"

	"github.com/pipewave-dev/go-pkg/pkg/observer"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

const fnDeleteStale = "deviceRepo.DeleteStale"

func (r *deviceRepo) DeleteStale(ctx context.Context, before time.Time) (deleted int, aErr aerror.AError) {
	var op observer.Operation
	ctx, op = r.obs.StartOperation(ctx, fnDeleteStale)
	defer op.Finish(aErr)

	tag, err := r.pool.Exec(ctx, `DELETE FROM devices WHERE last_seen_at < $1`, before)
	if err != nil {
		aErr = aerror.New(ctx, aerror.ErrUnexpectedDatabase, err)
		return 0, aErr
	}

	return int(tag.RowsAffected()), nil
}
