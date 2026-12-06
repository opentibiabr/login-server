package api

import (
	"fmt"

	"github.com/gin-gonic/gin"
	"github.com/opentibiabr/login-server/src/configs"
	"github.com/opentibiabr/login-server/src/logger"
)

// newRouter builds the HTTP router with an explicit proxy trust list, and returns
// the same list parsed for the X-Forwarded-Proto check.
//
// gin trusts every peer by default, so c.ClientIP() returns whatever the client
// puts in X-Forwarded-For or X-Real-IP. The per-IP rate limiter and the request
// log both key on c.ClientIP(), which let any client pick a fresh "IP" for each
// login attempt. Forwarded headers are now honoured only from the peers listed
// in LOGIN_TRUSTED_PROXIES (comma-separated IPs or CIDRs, read once by
// configs.getTrustedProxies); by default none are trusted and the TCP peer
// address is used.
//
// The list is validated once, by parseTrustedProxySet, before either consumer
// is configured. gin's own parser is more lenient (it reads
// "::ffff:192.0.2.1/0" as "::/0", i.e. every IPv6 peer), so letting gin decide
// on its own could leave the router trusting a list the X-Forwarded-Proto check
// rejected. Any rejection disables proxy trust in both.
func newRouter(proxies []string) (*gin.Engine, trustedProxySet) {
	router := gin.New()
	parsed, err := parseTrustedProxySet(proxies)
	if err == nil {
		err = router.SetTrustedProxies(ginTrustedProxies(proxies))
	}
	if err != nil {
		logger.Error(fmt.Errorf("invalid %s (%v): the whole list is ignored, no proxy is trusted and every request is attributed to the TCP peer address", configs.EnvLoginTrustedProxiesKey, err))
		_ = router.SetTrustedProxies(nil)
		return router, nil
	}
	if len(parsed) == 0 {
		logger.Info(fmt.Sprintf("%s is empty: forwarded client IP headers are ignored. Behind a reverse proxy, set it to the proxy address, otherwise all clients share one rate limit bucket.", configs.EnvLoginTrustedProxiesKey))
	}
	return router, parsed
}
