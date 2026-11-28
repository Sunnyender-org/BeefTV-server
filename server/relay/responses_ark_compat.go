package relay

import (
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

func responsesAdaptorForInfo(info *relaycommon.RelayInfo) channel.Adaptor {
	if info == nil || info.ChannelMeta == nil {
		return nil
	}
	return GetAdaptor(info.ApiType)
}
