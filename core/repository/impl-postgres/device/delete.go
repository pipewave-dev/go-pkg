package deviceRepo

import (
	"context"

	"github.com/pipewave-dev/go-pkg/pkg/observer"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

const fnDelete = "deviceRepo.Delete"

func (r *deviceRepo) Delete(ctx context.Context, token string) (aErr aerror.AError) {
	var op observer.Operation
	ctx, op = r.obs.StartOperation(ctx, fnDelete)
	defer op.Finish(aErr)

	// Deleting a token that is already gone is not an error: reaping a dead
	// token races with the client unregistering it.
	_, err := r.pool.Exec(ctx, `DELETE FROM devices WHERE token = $1`, token)
	if err != nil {
		aErr = aerror.New(ctx, aerror.ErrUnexpectedDatabase, err)
		return aErr
	}

	return nil
}
