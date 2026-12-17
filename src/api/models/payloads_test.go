package models

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRequestPayloadAcceptsLoginMetadata(t *testing.T) {
	raw := []byte(`{
		"type": "login",
		"email": "player@example.invalid",
		"password": "secret",
		"token": "123456",
		"trusteddevicetoken": "opaque-trusted-device",
		"trustdevice": true,
		"renewtrusteddevice": true,
		"devicename": "OTClient (Windows)",
		"stayloggedin": true,
		"clientversion": "15.20.99c34c",
		"clienttype": 2,
		"assetversion": "assets-sha",
		"devicecookie": "device-cookie"
	}`)

	var payload RequestPayload
	assert.Nil(t, json.Unmarshal(raw, &payload))
	assert.Equal(t, "login", payload.Type)
	assert.Equal(t, "15.20.99c34c", payload.ClientVersion)
	assert.Equal(t, uint32(2), payload.ClientType)
	assert.Equal(t, "assets-sha", payload.AssetVersion)
	assert.Equal(t, "device-cookie", payload.DeviceCookie)
	assert.Equal(t, "123456", payload.Token)
	assert.Equal(t, "opaque-trusted-device", payload.TrustedDeviceToken)
	assert.True(t, payload.TrustDevice)
	assert.True(t, payload.RenewTrustedDevice)
	assert.Equal(t, "OTClient (Windows)", payload.DeviceName)
}

func TestRequestPayloadAcceptsNewsMetadata(t *testing.T) {
	raw := []byte(`{
		"type": "news",
		"fromtimestamp": 123456,
		"isreturner": false,
		"showrewardnews": true
	}`)

	var payload RequestPayload
	assert.Nil(t, json.Unmarshal(raw, &payload))
	assert.Equal(t, "news", payload.Type)
	assert.Equal(t, uint64(123456), payload.FromTimestamp)
	assert.False(t, payload.IsReturner)
	assert.True(t, payload.ShowRewardNews)
}

func TestRequestPayloadAcceptsNewsViewedMetadata(t *testing.T) {
	raw := []byte(`{
		"type": "newsviewed",
		"viewedid": 107
	}`)

	var payload RequestPayload
	assert.Nil(t, json.Unmarshal(raw, &payload))
	assert.Equal(t, "newsviewed", payload.Type)
	assert.Equal(t, uint32(107), payload.ViewedID)
}

func TestRequestPayloadRenewalIsOffUnlessAsked(t *testing.T) {
	var payload RequestPayload
	assert.Nil(t, json.Unmarshal([]byte(`{"type": "login", "trusteddevicetoken": "opaque"}`), &payload))
	assert.False(t, payload.RenewTrustedDevice)
}

func TestLoginErrorPayloadLeavesOutTheNoticeWhenThereIsNone(t *testing.T) {
	plain, err := json.Marshal(LoginErrorPayload{ErrorCode: 6, ErrorMessage: "challenge"})
	assert.Nil(t, err)
	assert.NotContains(t, string(plain), "authenticatornotice")

	noticed, err := json.Marshal(LoginErrorPayload{ErrorCode: 6, ErrorMessage: "challenge", AuthenticatorNotice: "already used"})
	assert.Nil(t, err)
	assert.Contains(t, string(noticed), `"authenticatornotice":"already used"`)
}

func TestResponsePayloadAnnouncesRenewalOnlyWhenSet(t *testing.T) {
	plain, err := json.Marshal(ResponsePayload{})
	assert.Nil(t, err)
	assert.NotContains(t, string(plain), "trusteddevicerenewal")

	announced, err := json.Marshal(ResponsePayload{TrustedDeviceToken: "opaque", TrustedDeviceRenewal: true})
	assert.Nil(t, err)
	assert.Contains(t, string(announced), `"trusteddevicerenewal":true`)
}
