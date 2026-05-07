package app

import (
	"net/http"

	mwcore "github.com/PlatformCore/libpackage/core"
	mwlogging "github.com/PlatformCore/libpackage/logging"
	mwmetrics "github.com/PlatformCore/libpackage/metrics"
	mwrecovery "github.com/PlatformCore/libpackage/recovery"
	mwrequestid "github.com/PlatformCore/libpackage/requestid"
	mwsecurityheaders "github.com/PlatformCore/libpackage/securityheaders"
	mwtimeout "github.com/PlatformCore/libpackage/timeout"
	transportcore "github.com/PlatformCore/libpackage/transport/core"
)

func wireHTTPMiddleware(next http.Handler, admin bool) http.Handler {
	operation := "analytics.public"
	if admin {
		operation = "analytics.admin"
	}
	chain := []transportcore.Middleware{
		mwrecovery.HTTP(),
		mwrequestid.HTTP(),
		mwlogging.HTTP(),
		mwmetrics.HTTP(),
		mwsecurityheaders.HTTP(),
		mwtimeout.HTTP(),
	}
	wrapped := next
	for i := len(chain) - 1; i >= 0; i-- {
		wrapped = mwcore.HTTP(chain[i], operation)(wrapped)
	}
	return wrapped
}
