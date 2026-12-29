package immich

import (
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/Masterminds/semver/v3"
	"github.com/simulot/immich-go/internal/filetypes"
)

/*
ImmichClient is a proxy for immich services

Immich API documentation https://documentation.immich.app/docs/api/introduction
*/

type ImmichClient struct {
	client         *http.Client
	transport      *http.Transport
	endPoint       string        // Server API url
	key            string        // User KEY
	DeviceUUID     string        // Device
	Retries        int           // Number of attempts on 500 errors
	RetriesDelay   time.Duration // Duration between retries
	apiTraceWriter io.Writer     // If not nil, logs API calls to this writer

	supportedMediaTypes filetypes.SupportedMedia // Server's list of supported medias
	dryRun              bool                     //  If true, do not send any data to the server
	serverVersion       *semver.Version          // Parsed version of the connected server, set by GetAboutInfo
}

func (ic *ImmichClient) Version() *semver.Version {
	return ic.serverVersion
}

// SetServerVersion records the connected server's version. It is also used to
// share the detected version with auxiliary clients that do not query
// /server/about themselves.
func (ic *ImmichClient) SetServerVersion(version *semver.Version) {
	if version == nil {
		ic.serverVersion = nil
		return
	}
	v := *version
	ic.serverVersion = &v
}

// usesCursorSearch reports whether the server supports cursor pagination for
// metadata searches. Cursors were introduced in Immich v3.2.
func (ic *ImmichClient) usesCursorSearch() bool {
	return ic.serverVersion != nil && !ic.serverVersion.LessThan(semver.MustParse("3.2.0"))
}

// usesPatchAssetUpdates reports whether asset updates must use PATCH.
// Immich v4 replaced the legacy PUT endpoints.
func (ic *ImmichClient) usesPatchAssetUpdates() bool {
	return ic.serverVersion != nil && ic.serverVersion.Major() >= 4
}

// usesLegacyUploadFields reports whether the upload request should include
// fields that were removed from Immich v3's upload DTO.
func (ic *ImmichClient) usesLegacyUploadFields() bool {
	return ic.serverVersion == nil || ic.serverVersion.Major() < 3
}

func (ic *ImmichClient) SetEndPoint(endPoint string) {
	ic.endPoint = endPoint
}

func (ic *ImmichClient) GetEndPoint() string {
	return ic.endPoint
}

func (ic *ImmichClient) SetDeviceUUID(deviceUUID string) {
	ic.DeviceUUID = deviceUUID
}

func (ic *ImmichClient) SupportedMedia() filetypes.SupportedMedia {
	return ic.supportedMediaTypes
}

func (ic *ImmichClient) EnableAppTrace(rtd RoundTripperDecorator) {
	if rtd != nil {
		ic.client.Transport = rtd(ic.client.Transport)
	} else {
		ic.client.Transport = ic.transport
	}
}

type clientOption func(ic *ImmichClient) error

func OptionSetAPITrace(rtd RoundTripperDecorator) clientOption {
	return func(ic *ImmichClient) error {
		ic.EnableAppTrace(rtd)
		return nil
	}
}

func OptionVerifySSL(verify bool) clientOption {
	return func(ic *ImmichClient) error {
		ic.transport.TLSClientConfig.InsecureSkipVerify = verify
		return nil
	}
}

func OptionConnectionTimeout(d time.Duration) clientOption {
	return func(ic *ImmichClient) error {
		ic.client.Timeout = d
		ic.client.Transport.(*http.Transport).ResponseHeaderTimeout = d
		return nil
	}
}

func OptionDryRun(dryRun bool) clientOption {
	return func(ic *ImmichClient) error {
		ic.dryRun = dryRun
		return nil
	}
}

// Create a new ImmichClient
func NewImmichClient(endPoint string, key string, options ...clientOption) (*ImmichClient, error) {
	var err error
	deviceUUID, err := os.Hostname()
	if err != nil {
		return nil, err
	}

	// Create a custom HTTP client with SSL verification disabled
	// Add timeouts for #219
	// Info at https://www.loginradius.com/blog/engineering/tune-the-go-http-client-for-high-performance/
	// https://blog.cloudflare.com/the-complete-guide-to-golang-net-http-timeouts/
	// ![image](https://blog.cloudflare.com/content/images/2016/06/Timeouts-002.png)

	ic := ImmichClient{
		endPoint: endPoint + "/api",
		transport: &http.Transport{
			MaxIdleConns:        100,
			IdleConnTimeout:     2 * time.Second,
			TLSClientConfig:     &tls.Config{InsecureSkipVerify: true},
			MaxIdleConnsPerHost: 100,
			MaxConnsPerHost:     100,
			DialContext: (&net.Dialer{
				Timeout:   30 * time.Second,
				KeepAlive: 30 * time.Second,
			}).DialContext,
			TLSHandshakeTimeout:   30 * time.Second,
			ResponseHeaderTimeout: 20 * time.Minute,
		},
		key:          key,
		DeviceUUID:   deviceUUID,
		Retries:      1,
		RetriesDelay: time.Second * 1,
	}

	ic.client = &http.Client{
		Timeout:   time.Minute * 20,
		Transport: ic.transport,
	}

	for _, fn := range options {
		err := fn(&ic)
		if err != nil {
			return nil, err
		}
	}

	return &ic, nil
}
