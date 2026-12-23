package fileimports

// TransferReceipt identifies the published file for durable reconciliation.
// A nonempty receipt may accompany an error: publication must then be recovered.
type TransferReceipt struct {
	TargetPath     string
	TargetIdentity string
	SizeBytes      int64
	Copied         bool
}
