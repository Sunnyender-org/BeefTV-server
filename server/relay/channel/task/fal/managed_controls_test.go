package fal

import (
	"context"
	"net"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/dns/dnsmessage"
)

func TestManagedVideoControlsReachExistingFalSupplierWire(t *testing.T) {
	// Resolve fixture names locally: admission still performs its real public-IP
	// check, while this wire test requires no external DNS or provider request.
	dns, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	oldResolver := net.DefaultResolver
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, dns.LocalAddr().String())
	}}
	t.Cleanup(func() { net.DefaultResolver = oldResolver; dns.Close() })
	go func() {
		buf := make([]byte, 4096)
		for {
			n, peer, err := dns.ReadFrom(buf)
			if err != nil {
				return
			}
			var query dnsmessage.Message
			if query.Unpack(buf[:n]) != nil || len(query.Questions) != 1 {
				continue
			}
			question := query.Questions[0]
			reply := dnsmessage.Message{Header: dnsmessage.Header{ID: query.ID, Response: true, RecursionAvailable: true}, Questions: query.Questions}
			if question.Type == dnsmessage.TypeA {
				reply.Answers = []dnsmessage.Resource{{Header: dnsmessage.ResourceHeader{Name: question.Name, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET, TTL: 60}, Body: &dnsmessage.AResource{A: [4]byte{8, 8, 8, 8}}}}
			}
			if raw, err := reply.Pack(); err == nil {
				dns.WriteTo(raw, peer)
			}
		}
	}()
	installFullH3Catalog(t)
	vhs := ""
	for _, id := range ratio_setting.FalH3StyleModels() {
		style, _ := ratio_setting.FalH3StyleForModel(id)
		if style.Slug == "vhs" {
			vhs = id
		}
	}
	require.NotEmpty(t, vhs)
	for _, tc := range []struct {
		name, model, options, references string
		want                             map[string]any
	}{
		{
			"middle frame and explicit controls", ratio_setting.FalH3MaxModel,
			`"middle_frame_time":2.5,"prompt_expansion_mode":"quality","enable_safety_checker":false`,
			`{"kind":"image","role":"first_frame","url":"https://media.example.invalid/start.png"},{"kind":"image","role":"middle_frame","url":"https://media.example.invalid/middle.png"},{"kind":"image","role":"last_frame","url":"https://media.example.invalid/end.png"}`,
			map[string]any{"middle_frame_time": 2.5, "prompt_expansion_mode": "quality", "enable_safety_checker": false, "middle_image_url": "https://media.example.invalid/middle.png"},
		},
		{
			"VHS damage", vhs, `"damage_level":"heavy"`,
			`{"kind":"image","role":"first_frame","url":"https://media.example.invalid/start.png"}`,
			map[string]any{"damage_level": "heavy", "image_url": "https://media.example.invalid/start.png"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, body, _, err := service.DecodeMediaTaskRequest([]byte(`{"task_ref":"original-control-attempt","media_type":"video","model":"` + tc.model + `","operation":"image_to_video","input":{"prompt":"motion","references":[` + tc.references + `]},"options":{"seconds":5,"resolution":"768p","seed":0,` + tc.options + `}}`))
			require.NoError(t, err)
			c, info := requestContext(string(body))
			info.OriginModelName, info.UpstreamModelName = tc.model, tc.model
			plan, err := buildPlan(c, info)
			require.NoError(t, err)
			adaptor := &TaskAdaptor{plan: plan}
			reader, err := adaptor.BuildRequestBody(c, info)
			require.NoError(t, err)
			var wire map[string]any
			require.NoError(t, common.DecodeJson(reader, &wire))
			for key, value := range tc.want {
				require.Equal(t, value, wire[key], key)
			}
			require.Equal(t, float64(0), wire["seed"])
			require.NotContains(t, wire, "content")
			require.NotContains(t, wire, "task_ref")
		})
	}
}
