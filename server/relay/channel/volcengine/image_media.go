package volcengine

import (
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

func (a *Adaptor) SupportsDirectImageMedia(info *relaycommon.RelayInfo) bool {
	return seedreamRelayFamily(info) != ""
}
