package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

func (h *Handler) streamRoute(w http.ResponseWriter, r *http.Request, id sessionID) {
	if !requireMethod(w, r, http.MethodGet) || !noParameters(w, r) {
		return
	}
	done, err := h.auth.sessionDone(id)
	if err != nil {
		authError(w, err)
		return
	}
	frames, stop, err := h.feed.broker.subscribe(r.Context(), id)
	if err != nil {
		authError(w, err)
		return
	}
	defer stop()
	controller := http.NewResponseController(w)
	// The connection's normal absolute HTTP write timeout is replaced only for
	// this authenticated capped stream. Each frame has its own short deadline.
	if err = controller.SetWriteDeadline(time.Time{}); err != nil {
		webError(w, 503, "unavailable", "Streaming unavailable")
		return
	}
	w.Header().Set(contentTypeHeader, "text/event-stream; charset=utf-8")
	w.Header().Set(cacheHeader, "no-store")
	w.WriteHeader(http.StatusOK)
	for {
		select {
		case <-r.Context().Done():
			return
		case <-done:
			return
		case frame, open := <-frames:
			if !open {
				return
			}
			// Recheck on each frame even if revocation and an invalidation race.
			select {
			case <-done:
				return
			default:
			}
			if err := writeInvalidation(w, controller, frame); err != nil {
				return
			}
		}
	}
}

func writeInvalidation(w http.ResponseWriter, controller *http.ResponseController, frame Invalidation) error {
	data, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if deadlineErr := controller.SetWriteDeadline(time.Now().Add(2 * time.Second)); deadlineErr != nil {
		return deadlineErr
	}
	if _, err = fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
		return err
	}
	if flushErr := controller.Flush(); flushErr != nil {
		return flushErr
	}
	return controller.SetWriteDeadline(time.Time{})
}
