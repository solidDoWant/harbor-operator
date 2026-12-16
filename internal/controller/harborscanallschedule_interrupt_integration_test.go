//go:build integration

package controller_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	harborv1alpha1 "github.com/solidDoWant/harbor-operator/api/v1alpha1"
	"github.com/solidDoWant/harbor-operator/internal/harbor"
	"github.com/solidDoWant/harbor-operator/test/harborfixture"
)

// scanAllWriteKey marks a proxied request as a write that sets a scan-all schedule.
type scanAllWriteKey struct{}

// scanAllFaultProxy forwards to Harbor and lets a test act at a fixed point of the operator's scan-all calls: after
// Harbor accepted a write that sets the schedule, before the operator gets the answer.
type scanAllFaultProxy struct {
	*httptest.Server

	mu        sync.Mutex
	afterSet  func()
	failReads int
}

func newScanAllFaultProxy(t *testing.T, target string) *scanAllFaultProxy {
	t.Helper()

	targetURL, err := url.Parse(target)
	require.NoError(t, err)

	proxy := &scanAllFaultProxy{}
	forward := httputil.NewSingleHostReverseProxy(targetURL)
	forward.ModifyResponse = func(response *http.Response) error {
		if response.Request.Context().Value(scanAllWriteKey{}) != nil && response.StatusCode == http.StatusOK {
			if hook := proxy.takeAfterSet(); hook != nil {
				hook()
			}
		}

		return nil
	}

	proxy.Server = httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		request.Host = targetURL.Host

		if strings.HasSuffix(request.URL.Path, "/system/scanAll/schedule") {
			switch request.Method {
			case http.MethodGet:
				if proxy.takeFailedRead() {
					http.Error(writer, `{"errors":[{"code":"INTERNAL_SERVER_ERROR","message":"injected by the test"}]}`, http.StatusInternalServerError)
					return
				}
			case http.MethodPut:
				body, err := io.ReadAll(request.Body)
				if err != nil {
					http.Error(writer, err.Error(), http.StatusBadRequest)
					return
				}

				request.Body = io.NopCloser(bytes.NewReader(body))

				var sent struct {
					Schedule struct {
						Type string `json:"type"`
					} `json:"schedule"`
				}
				if json.Unmarshal(body, &sent) == nil && sent.Schedule.Type != "None" {
					request = request.WithContext(context.WithValue(request.Context(), scanAllWriteKey{}, true))
				}
			}
		}

		forward.ServeHTTP(writer, request)
	}))
	t.Cleanup(proxy.Close)

	return proxy
}

// onNextSet runs hook once, after Harbor accepts the next write that sets the schedule.
func (p *scanAllFaultProxy) onNextSet(hook func()) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.afterSet = hook
}

// failNextReads answers the next count reads of the schedule with a server error.
func (p *scanAllFaultProxy) failNextReads(count int) {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.failReads = count
}

func (p *scanAllFaultProxy) takeAfterSet() func() {
	p.mu.Lock()
	defer p.mu.Unlock()

	hook := p.afterSet
	p.afterSet = nil

	return hook
}

func (p *scanAllFaultProxy) takeFailedRead() bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.failReads == 0 {
		return false
	}

	p.failReads--

	return true
}

// Not parallel: a Harbor has one scan-all schedule.
func TestScanAllScheduleDeletedWhileHarborSetsIt(t *testing.T) {
	instance := harborfixture.FromEnv(t)
	admin, err := harbor.NewClient(harbor.ConnectionConfig{URL: instance.URL, Username: instance.Username, Password: instance.Password})
	require.NoError(t, err)

	require.NoError(t, admin.DeleteScanAllSchedule(t.Context()))
	t.Cleanup(func() { _ = admin.DeleteScanAllSchedule(context.Background()) })

	proxy := newScanAllFaultProxy(t, instance.URL)
	proxied := *instance
	proxied.URL = proxy.URL

	cl := startOperator(t)
	namespace := newNamespace(t, cl, "scanall-cut")
	connection := readyConnection(t, cl, &proxied, namespace, nil)

	for _, test := range []struct {
		name string
		// failReadBack makes the read after the write fail, so the operator never learns the schedule's ID.
		failReadBack bool
	}{
		{name: "the schedule is removed when the resource is deleted before its ID is recorded"},
		{name: "the schedule is removed when its ID could never be read", failReadBack: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			schedule := newScanAllSchedule(namespace, harborfixture.UniqueName(t, "cut"), connection)
			key := client.ObjectKeyFromObject(schedule)

			deleted := make(chan error, 1)

			proxy.onNextSet(func() {
				if test.failReadBack {
					proxy.failNextReads(1)
				}

				// Harbor now has the schedule; the resource is deleted before the operator hears back.
				deleted <- cl.Delete(context.Background(), &harborv1alpha1.HarborScanAllSchedule{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}})
			})

			require.NoError(t, cl.Create(t.Context(), schedule))
			require.NoError(t, <-deleted)

			awaitScanAllScheduleGone(t, cl, key, "the deleted resource should be released")

			current, err := admin.GetScanAllSchedule(t.Context())
			require.NoError(t, err)

			if !assert.Nil(t, current, "Harbor must not keep a schedule that the deleted resource set") {
				logEvents(t, cl, namespace)
			}
		})
	}
}
