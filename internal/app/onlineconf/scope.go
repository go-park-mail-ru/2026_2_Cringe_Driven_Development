package onlineconf

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strconv"

	identityv1 "github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/gen/cellestial/identity/v1"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/productconfig"
	"github.com/go-park-mail-ru/2026_2_Cringe_Driven_Development/internal/transport/http/httperr"
)

// consumerScope определяет единственного потребителя по DNS SAN проверенного сертификата.
func consumerScope(r *http.Request) string {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		return ""
	}
	var scope string
	for _, candidate := range []string{"identity", "workspace", "bff"} {
		for _, san := range r.TLS.PeerCertificates[0].DNSNames {
			if san == candidate+".internal.cellestial.ru" {
				if scope != "" && scope != candidate {
					return ""
				}
				scope = candidate
			}
		}
	}
	return scope
}

// serviceKeyMatches проверяет единственное значение сервисного заголовка.
func serviceKeyMatches(r *http.Request, header, key string) bool {
	values := r.Header.Values(header)
	if key == "" || len(values) != 1 || values[0] == "" {
		return false
	}
	actual, expected := sha256.Sum256([]byte(values[0])), sha256.Sum256([]byte(key))
	return subtle.ConstantTimeCompare(actual[:], expected[:]) == 1
}

// scopedHandler выдаёт представление для удостоверенного потребителя и пользователя сессии.
func scopedHandler(sessions identityv1.SessionClient, read func(context.Context) (ProductView, error), bffKey, workspaceKey string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		scope := consumerScope(r)
		allowed := scope == "identity" ||
			scope == "bff" && serviceKeyMatches(r, "X-BFF-Key", bffKey) ||
			scope == "workspace" && serviceKeyMatches(r, productconfig.WorkspaceKeyHeader, workspaceKey)
		if r.URL.Path == productconfig.FrontendPath {
			allowed = allowed && scope == "bff"
			scope = "frontend"
		}
		if !allowed {
			httperr.Write(w, http.StatusForbidden, "s2s_forbidden", "service access forbidden")
			return
		}
		var userID int64
		if actors := r.Header.Values(productconfig.WorkspaceActorHeader); len(actors) != 0 {
			if scope != "workspace" || len(actors) != 1 || len(r.Header.Values("Authorization")) != 0 {
				httperr.Write(w, http.StatusForbidden, "s2s_forbidden", "service access forbidden")
				return
			}
			var err error
			userID, err = strconv.ParseInt(actors[0], 10, 64)
			if err != nil || userID <= 0 {
				httperr.Write(w, http.StatusBadRequest, "invalid_actor", "invalid Workspace actor")
				return
			}
		} else {
			userID = productUser(w, r, sessions)
			if userID == 0 {
				return
			}
		}
		view, err := read(r.Context())
		result, ok := scopeSettings(view, scope, userID)
		if err != nil || !ok {
			httperr.Write(w, http.StatusServiceUnavailable, "onlineconf_unavailable", "onlineconf snapshot unavailable")
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}

// scopeSettings вычисляет флаги и копирует JSON-значения только из заданного скоупа.
func scopeSettings(view ProductView, scope string, userID int64) (productconfig.Scope, bool) {
	if view.entries == nil {
		return productconfig.Scope{}, false
	}
	result := productconfig.Scope{Flags: map[string]bool{}, Configs: map[string]json.RawMessage{}}
	for name, entry := range view.entries {
		if entry.Scope != scope || !validKeyName(name, scope) {
			continue
		}
		switch entry.Type {
		case "flag":
			enabled, state := view.Flag(name, userID)
			if state != Found {
				return productconfig.Scope{}, false
			}
			result.Flags[name] = enabled
		case "config":
			result.Configs[name] = entry.Data["value"]
		}
	}
	return result, true
}
