package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"

	"github.com/zljsdsa123/freepi-cliproxy/internal/auth"
	"github.com/zljsdsa123/freepi-cliproxy/internal/executor"
	"github.com/zljsdsa123/freepi-cliproxy/internal/freepi"
	"github.com/zljsdsa123/freepi-cliproxy/internal/models"
	"github.com/zljsdsa123/freepi-cliproxy/internal/quota"
	"github.com/zljsdsa123/freepi-cliproxy/internal/wire"
)

type identifierResponse struct {
	Identifier string `json:"identifier"`
}

// HandleMethod routes one host RPC to its implementation.
func HandleMethod(method string, request []byte) ([]byte, error) {
	switch method {
	case pluginabi.MethodPluginRegister, pluginabi.MethodPluginReconfigure:
		applyConfig(request)
		return wire.OKEnvelope(newRegistration())
	case pluginabi.MethodModelStatic, pluginabi.MethodModelForAuth:
		// The host calls this on its own timeline; never block registration on
		// the catalog endpoint. A cache miss returns the built-in list and the
		// fetch runs in the background for the next call.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		return wire.OKEnvelope(pluginapi.ModelResponse{Provider: freepi.ProviderName, Models: models.Infos(ctx)})
	case pluginabi.MethodAuthIdentifier, pluginabi.MethodExecutorIdentifier:
		return wire.OKEnvelope(identifierResponse{Identifier: freepi.ProviderName})
	case pluginabi.MethodAuthParse:
		response, err := auth.ParseAuth(request)
		if err != nil {
			return nil, err
		}
		return wire.OKEnvelope(response)
	case pluginabi.MethodAuthLoginStart:
		result, err := auth.StartLogin(request)
		if err != nil {
			return nil, err
		}
		return wire.OKEnvelope(json.RawMessage(result))
	case pluginabi.MethodAuthLoginPoll:
		result, err := auth.PollLogin(request)
		if err != nil {
			return nil, err
		}
		return wire.OKEnvelope(json.RawMessage(result))
	case pluginabi.MethodAuthRefresh:
		return auth.RefreshAuth(request)
	case pluginabi.MethodExecutorExecute:
		return executor.Execute(request)
	case pluginabi.MethodExecutorExecuteStream:
		return executor.ExecuteStream(request)
	case pluginabi.MethodExecutorCountTokens:
		return executor.CountTokens(request)
	case pluginabi.MethodQuotaIdentifier:
		return wire.OKEnvelope(identifierResponse{Identifier: freepi.ProviderName})
	case pluginabi.MethodQuotaDescribe:
		return quota.DescribeQuota(request)
	case pluginabi.MethodQuotaFetch:
		return quota.FetchQuota(request)
	case pluginabi.MethodQuotaReset:
		return quota.ResetQuota(request)
	default:
		return wire.ErrorEnvelope("unknown_method", fmt.Sprintf("unknown method: %s", method)), nil
	}
}
