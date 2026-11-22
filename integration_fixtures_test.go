package appdgo_test

import "appdgo/internal/testsupport"

const testToken = testsupport.HAToken

// Keep the runtime tests on the same fixtures as the app test packages.
var (
	newHA              = testsupport.NewHA
	startRuntime       = testsupport.StartRuntime
	waitFor            = testsupport.WaitFor
	snap               = testsupport.Snapshot
	waitOp             = testsupport.WaitOperation
	configure          = testsupport.Configure
	waitAppReady       = testsupport.WaitAppReady
	tuningStatus       = testsupport.ReadAppStatus[map[string]any]
	registerFixtureApp = testsupport.RegisterApp
)
