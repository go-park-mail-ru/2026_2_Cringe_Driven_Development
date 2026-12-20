package yookassa

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"
)

// ReconcileNotification принимает недоверенные ID как подсказку для серверной сверки.
type ReconcileNotification func(context.Context, uuid.UUID, string) error

// Notifications обрабатывает оповещения на отдельной границе, не меняя состояние по телу запроса.
func Notifications(reconcile ReconcileNotification) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhooks/yookassa", func(w http.ResponseWriter, r *http.Request) {
		var event struct {
			Type   string `json:"type"`
			Event  string `json:"event"`
			Object struct {
				ID       string   `json:"id"`
				Metadata metadata `json:"metadata"`
			} `json:"object"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&event); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if event.Type == "notification" && (event.Event == "payment.succeeded" || event.Event == "payment.canceled") {
			intent, err := uuid.Parse(event.Object.Metadata.Intent)
			_, idErr := uuid.Parse(event.Object.ID)
			if err == nil && idErr == nil && reconcile(r.Context(), intent, event.Object.ID) != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}
