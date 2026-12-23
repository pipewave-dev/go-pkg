package deviceRepo

import (
	"context"

	"github.com/pipewave-dev/go-pkg/pkg/observer"
	"github.com/pipewave-dev/go-pkg/shared/aerror"
)

const fnDelete = "deviceRepo.Delete"

func (r *deviceRepo) Delete(ctx context.Context, userID string, token string) (aErr aerror.AError) {
	var op observer.Operation
	ctx, op = r.obs.StartOperation(ctx, fnDelete)
	defer op.Finish(aErr)

	// Deleting a token that is already gone, or owned by someone else, is not
	// an error: reaping a dead token races with the client unregistering it,
	// and the user_id predicate below means a mismatched owner simply matches
	// zero rows rather than erroring — both are treated as a no-op success.
	_, err := r.pool.Exec(ctx, `DELETE FROM devices WHERE token = $1 AND user_id = $2`, token, userID)
	if err != nil {
		aErr = aerror.New(ctx, aerror.ErrUnexpectedDatabase, err)
		return aErr
	}

	return nil
}
