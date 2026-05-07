package middleware

// This file intentionally imports the shared middleware wrapper SDK from lib v13.
// Transport middleware is configured at the inbound adapter layer only.
// Engine packages used by business logic must live under /pkg, not here.

import (
	_ "github.com/PlatformCore/libpackage/middleware/core"
	_ "github.com/PlatformCore/libpackage/middleware/logging"
	_ "github.com/PlatformCore/libpackage/middleware/metrics"
	_ "github.com/PlatformCore/libpackage/middleware/recovery"
	_ "github.com/PlatformCore/libpackage/middleware/requestid"
	_ "github.com/PlatformCore/libpackage/middleware/securityheaders"
	_ "github.com/PlatformCore/libpackage/middleware/timeout"
	_ "github.com/PlatformCore/libpackage/middleware/tracing"
)
