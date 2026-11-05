package ada

import _ "embed"

// ScheduleMetadata is the shared configuration contract for ScheduleConfig.
//
//go:embed schedule.meta.yaml
var ScheduleMetadata []byte
