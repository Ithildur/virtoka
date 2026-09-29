package provider

import "time"

// ShutdownGrace is the graceful period before an authorized forced stop.
const ShutdownGrace = 3 * time.Minute
