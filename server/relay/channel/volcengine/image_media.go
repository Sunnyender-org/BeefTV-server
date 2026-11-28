package volcengine

import (
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

func (a *Adaptor) SupportsDirectImageMedia(info *relaycommon.RelayInfo) bool {
	return dto.SeedreamFamily(info.UpstreamModelName) != ""
}
