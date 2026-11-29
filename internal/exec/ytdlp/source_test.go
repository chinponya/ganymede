package ytdlp

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

const testCDNBase = "https://d3stzm2eumvgb4.cloudfront.net/b6222746f0ff7336158b_itssaku_318451204834_1795904424"

func TestChunkedPlaylistURL(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  string
		ok    bool
	}{
		{"muted 1080p60", testCDNBase + "/1080p60/index-muted-BIRERYPIHY.m3u8", testCDNBase + "/chunked/index-muted-BIRERYPIHY.m3u8", true},
		{"dvr 360p30", testCDNBase + "/360p30/index-dvr.m3u8", testCDNBase + "/chunked/index-dvr.m3u8", true},
		{"rendition without fps", testCDNBase + "/480p/index-dvr.m3u8", testCDNBase + "/chunked/index-dvr.m3u8", true},
		{"query preserved", testCDNBase + "/720p60/index-dvr.m3u8?sig=abc&token=x", testCDNBase + "/chunked/index-dvr.m3u8?sig=abc&token=x", true},
		{"audio only", testCDNBase + "/audio_only/index-muted-BIRERYPIHY.m3u8", "", false},
		{"storyboard", testCDNBase + "/storyboards/2943711114-high-0.jpg", "", false},
		{"rendition at root", "https://example.com/1080p60.m3u8", "", false},
		{"no base before rendition", "https://example.com/1080p60/index-dvr.m3u8", "", false},
		{"no scheme", "example.com/base/1080p60/index-dvr.m3u8", "", false},
		{"empty", "", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := chunkedPlaylistURL(tt.input)
			assert.Equal(t, tt.ok, ok)
			assert.Equal(t, tt.want, got)
		})
	}
}

type fakeSourceProber struct {
	height, fps int
	err         error
	calls       []string
}

func (p *fakeSourceProber) ProbeSource(_ context.Context, playlistURL string) (int, int, error) {
	p.calls = append(p.calls, playlistURL)
	return p.height, p.fps, p.err
}

func ptr[T any](v T) *T { return &v }

func videoFormat(id string, height int64, rendition string) Format {
	return Format{
		FormatID: id,
		Vcodec:   "avc1.64002A",
		Height:   ptr(height),
		Tbr:      ptr(1000.0),
		URL:      testCDNBase + "/" + rendition + "/index-muted-BIRERYPIHY.m3u8",
	}
}

func transcodedInfo(extra ...Format) *YTDLPVideoInfo {
	formats := []Format{
		{FormatID: "sb0", Vcodec: "none", Height: ptr(int64(124)), Vbr: ptr(0.0), ABR: ptr(0.0), URL: testCDNBase + "/storyboards/2943711114-high-0.jpg"},
		{FormatID: "Audio_Only", Vcodec: "none", URL: testCDNBase + "/audio_only/index-muted-BIRERYPIHY.m3u8"},
		videoFormat("360p", 360, "360p30"),
		videoFormat("720p60", 720, "720p60"),
		videoFormat("1080p60", 1080, "1080p60"),
	}
	return &YTDLPVideoInfo{Formats: append(formats, extra...)}
}

func TestQualitiesFromInfoAddsProbedSource(t *testing.T) {
	t.Parallel()

	prober := &fakeSourceProber{height: 1440, fps: 60}
	svc := NewYtDlpService(YtDlpOptions{SourceProber: prober})

	got := svc.qualitiesFromInfo(t.Context(), "vod", transcodedInfo(), "best")

	assert.Equal(t, []string{"1080p60", "360p", "720p60", "Audio_Only", "1440p60"}, QualityIDs(got))
	assert.Equal(t, []string{testCDNBase + "/chunked/index-muted-BIRERYPIHY.m3u8"}, prober.calls)
	source, ok := FindQuality(got, "1440p60")
	assert.True(t, ok)
	assert.Equal(t, testCDNBase+"/chunked/index-muted-BIRERYPIHY.m3u8", source.DirectURL)
	listed, ok := FindQuality(got, "1080p60")
	assert.True(t, ok)
	assert.Empty(t, listed.DirectURL)
}

func TestQualitiesFromInfoOmitsFPSWhenUnknown(t *testing.T) {
	t.Parallel()

	svc := NewYtDlpService(YtDlpOptions{SourceProber: &fakeSourceProber{height: 1440}})

	got := svc.qualitiesFromInfo(t.Context(), "vod", transcodedInfo(), "best")

	_, ok := FindQuality(got, "1440p")
	assert.True(t, ok)
}

func TestQualitiesFromInfoSkipsSource(t *testing.T) {
	t.Parallel()

	listedSource := videoFormat("1440p60__source_", 1440, "chunked")
	tests := []struct {
		name      string
		prober    *fakeSourceProber
		info      *YTDLPVideoInfo
		requested string
		wantProbe bool
	}{
		{"source not higher", &fakeSourceProber{height: 1080, fps: 60}, transcodedInfo(), "best", true},
		{"probe error", &fakeSourceProber{err: errors.New("403 Forbidden")}, transcodedInfo(), "best", true},
		{"source already listed", &fakeSourceProber{height: 1440, fps: 60}, transcodedInfo(listedSource), "best", false},
		{"chunked already listed", &fakeSourceProber{height: 1440, fps: 60}, transcodedInfo(videoFormat("chunked", 1080, "chunked")), "best", false},
		{"no video formats", &fakeSourceProber{height: 1440, fps: 60}, &YTDLPVideoInfo{Formats: []Format{{FormatID: "Audio_Only", Vcodec: "none"}}}, "best", false},
		{"audio requested", &fakeSourceProber{height: 1440, fps: 60}, transcodedInfo(), "audio", false},
		{"listed height requested", &fakeSourceProber{height: 1440, fps: 60}, transcodedInfo(), "1080", false},
		{"lower height requested", &fakeSourceProber{height: 1440, fps: 60}, transcodedInfo(), "480p30", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := NewYtDlpService(YtDlpOptions{SourceProber: tt.prober})

			got := svc.qualitiesFromInfo(t.Context(), "vod", tt.info, tt.requested)

			for _, q := range got {
				assert.Empty(t, q.DirectURL, "quality %s", q.ID)
			}
			assert.Equal(t, tt.wantProbe, len(tt.prober.calls) > 0)
		})
	}
}

func TestQualitiesFromInfoWithoutProber(t *testing.T) {
	t.Parallel()

	svc := NewYtDlpService(YtDlpOptions{})

	got := svc.qualitiesFromInfo(t.Context(), "vod", transcodedInfo(), "best")

	assert.Equal(t, []string{"1080p60", "360p", "720p60", "Audio_Only"}, QualityIDs(got))
}

func TestQualitiesFromInfoProbesForRequest(t *testing.T) {
	t.Parallel()

	for _, requested := range []string{"best", "source", "Source", "1440", "1440p60"} {
		t.Run(requested, func(t *testing.T) {
			svc := NewYtDlpService(YtDlpOptions{SourceProber: &fakeSourceProber{height: 1440, fps: 60}})

			got := svc.qualitiesFromInfo(t.Context(), "vod", transcodedInfo(), requested)

			source, ok := SourceQuality(got)
			assert.True(t, ok)
			assert.Equal(t, "1440p60", source.ID)
		})
	}
}

func TestQualitiesFromInfoIgnoresUnlistedFormatsForSource(t *testing.T) {
	t.Parallel()

	unlisted := videoFormat("1440p60", 1440, "1440p60")
	unlisted.Vbr = ptr(0.0)
	unlisted.ABR = ptr(0.0)
	prober := &fakeSourceProber{height: 1440, fps: 60}
	svc := NewYtDlpService(YtDlpOptions{SourceProber: prober})

	got := svc.qualitiesFromInfo(t.Context(), "vod", transcodedInfo(unlisted), "best")

	assert.Equal(t, []string{testCDNBase + "/chunked/index-muted-BIRERYPIHY.m3u8"}, prober.calls)
	_, ok := FindQuality(got, "1440p60")
	assert.True(t, ok)
}

func TestSourceQualityWithoutSource(t *testing.T) {
	t.Parallel()

	_, ok := SourceQuality([]VideoQuality{{ID: "1080p60"}, {ID: "Audio_Only"}})
	assert.False(t, ok)
}
