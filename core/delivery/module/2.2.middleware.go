package moduledelivery

import (
	"context"
	"net/http"

	"github.com/pipewave-dev/go-pkg/shared/actx"
)

func (m *moduleDelivery) AllMiddilewares(h http.Handler) http.Handler {
	mw := []Middleware{
		m.mw.JSONLogFmt(nil),
		m.mw.RequestID(func(ctx context.Context, rId string) context.Context {
			aCtx := actx.From(ctx)
			aCtx.SetTraceID(rId)
			return aCtx.Context
		}),
		m.mw.PanicRecover(),
		// m.mw.InjectCmdQueue(),
	}
	if m.c.Env().Otel.Enabled {
		mw = append(mw, m.mw.Otel())
	}
	if m.c.Env().Cors.Enabled {
		mw = append(mw, m.corsMiddleware)
	}
	return chain(h, mw...)
}

func (m *moduleDelivery) WsMiddlewares(h http.Handler) http.Handler {
	return chain(h,
		m.mw.RequestID(func(ctx context.Context, rId string) context.Context {
			aCtx := actx.From(ctx)
			aCtx.SetTraceID(rId)
			return aCtx.Context
		}),
		m.corsMiddleware,
	)
}

func chain(h http.Handler, middlewares ...Middleware) http.Handler {
	for i := len(middlewares) - 1; i >= 0; i-- {
		h = middlewares[i](h)
	}
	return h
}

func (m *moduleDelivery) corsMiddleware(next http.Handler) http.Handler {
	config := m.c.Env().Cors
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && config.IsAllowedOrigin(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			// DELETE is required by DELETE /api/v1/devices/{token}, which is
			// mounted on this same client listener and wrapped in this chain.
			// Without it a browser's preflight succeeds but the browser then
			// blocks the actual DELETE.
			w.Header().Set("Access-Control-Allow-Methods", "POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Pipewave-ID")
		}

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}
