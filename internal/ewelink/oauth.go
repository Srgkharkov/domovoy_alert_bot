package ewelink

import (
	"crypto/subtle"
	"html"
	"log/slog"
	"net/http"
	"regexp"
)

var regionRe = regexp.MustCompile(`^[a-z]{2}$`)

// OAuthHandler receives the redirect after the user signs in on the eWeLink
// page (?code=&region=&state=) and stores the token. The state must match
// OAuthState, so only links produced by AuthURL are accepted.
func OAuthHandler(c *Client, log *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		code, region, state := q.Get("code"), q.Get("region"), q.Get("state")
		page := func(status int, msg string) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`<!doctype html><meta charset="utf-8"><title>Домовой</title>` +
				`<p style="font:18px sans-serif;margin:3em">` + html.EscapeString(msg) + `</p>`))
		}
		if subtle.ConstantTimeCompare([]byte(state), []byte(c.OAuthState())) != 1 {
			log.Warn("ewelink oauth: bad state", "remote", r.RemoteAddr)
			page(http.StatusForbidden, "Ссылка недействительна. Получите новую: domovoy ewelink auth")
			return
		}
		if code == "" || (region != "" && !regionRe.MatchString(region)) {
			page(http.StatusBadRequest, "В ответе eWeLink нет кода авторизации.")
			return
		}
		t, err := c.Exchange(r.Context(), code, region)
		if err != nil {
			log.Error("ewelink oauth exchange", "err", err)
			page(http.StatusBadGateway, "Не удалось получить токен eWeLink. Подробности в логах бота.")
			return
		}
		log.Info("ewelink authorized", "region", t.Region, "expires", t.ExpiresAt)
		page(http.StatusOK, "✅ eWeLink подключён. Эту вкладку можно закрыть.")
	})
}
