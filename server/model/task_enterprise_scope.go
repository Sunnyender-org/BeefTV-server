package model

// Enterprise tasks are new and always persist WalletMarket at submission.
// Preserve legacy domestic/global task access while adding the enterprise boundary.
func TaskMatchesEnterpriseBoundary(task *Task, market string) bool {
	if task == nil {
		return false
	}
	return (task.PrivateData.WalletMarket == WalletMarketEnterprise) == (market == WalletMarketEnterprise)
}
