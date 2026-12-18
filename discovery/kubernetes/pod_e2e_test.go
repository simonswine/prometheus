// Copyright The Prometheus Authors
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package kubernetes

import (
	"context"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/tools/cache"

	"github.com/prometheus/prometheus/config"
	"github.com/prometheus/prometheus/discovery/targetgroup"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/scrape"
	"github.com/prometheus/prometheus/util/teststorage"
)

func TestTrimInformerPodScrapeParity(t *testing.T) {
	if testing.Short() {
		t.Skip("large informer and scrape integration test")
	}
	untrimmed, _ := runTrimInformerPodScrape(t, false, 1)
	trimmed, _ := runTrimInformerPodScrape(t, true, 1)
	require.Equal(t, untrimmed, trimmed)
	t.Logf("both modes discovered %d pods and scraped the same %d labeled series", trimInformerScrapePodCount, len(trimmed))
}

func BenchmarkTrimInformerPodScrape(b *testing.B) {
	for _, mode := range []struct {
		name string
		trim bool
	}{{"before", false}, {"after", true}} {
		b.Run(mode.name, func(b *testing.B) {
			b.ReportAllocs()
			var liveHeap uint64
			for b.Loop() {
				_, liveHeap = runTrimInformerPodScrape(b, mode.trim, 4)
			}
			b.ReportMetric(float64(liveHeap), "postGC_heap_B")
		})
	}
}

const trimInformerScrapePodCount = 20_000

func runTrimInformerPodScrape(t testing.TB, trim bool, updateRounds int) (map[string]string, uint64) {
	t.Helper()
	const podCount, scrapeEvery = trimInformerScrapePodCount, 100
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/probe/metrics" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		fmt.Fprintln(w, "pod_e2e_test_metric 1")
	}))
	defer server.Close()
	host, portText, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.ParseInt(portText, 10, 32)
	require.NoError(t, err)

	wantPods := make(map[string]struct{}, podCount/scrapeEvery)
	podList := &v1.PodList{Items: make([]v1.Pod, 0, podCount)}
	for i := range podCount {
		pod := makeInitContainerPods()
		pod.Name = fmt.Sprintf("pod-%05d", i)
		pod.UID = ""
		pod.Labels = map[string]string{"app": fmt.Sprintf("app-%02d", i%31), "generation": "0"}
		pod.Annotations = map[string]string{"prometheus.io/path": "/probe/metrics"}
		pod.ManagedFields = []metav1.ManagedFieldsEntry{{
			Manager: "controller", FieldsType: "FieldsV1",
			FieldsV1: metav1.NewFieldsV1(`{"f:spec":{"f:containers":{}}}`),
		}}
		pod.Status.PodIP = host
		pod.Status.Phase = v1.PodRunning
		pod.Spec.Containers[0].Ports[0].ContainerPort = int32(port)
		pod.Spec.Containers[0].Env = []v1.EnvVar{{Name: "CONFIG", Value: strings.Repeat("x", 1024)}}
		if i%scrapeEvery == 0 {
			pod.Annotations["prometheus.io/scrape"] = "true"
			wantPods[pod.Name] = struct{}{}
		}
		podList.Items = append(podList.Items, *pod)
	}

	const cfgYAML = `
scrape_configs:
- job_name: kubernetes-pods
  scrape_interval: 250ms
  scrape_timeout: 200ms
  relabel_configs:
  - source_labels: [__meta_kubernetes_pod_annotation_prometheus_io_scrape]
    action: keep
    regex: "true"
  - source_labels: [__meta_kubernetes_pod_container_init]
    action: drop
    regex: "true"
  - source_labels: [__meta_kubernetes_pod_annotation_prometheus_io_path]
    action: replace
    target_label: __metrics_path__
    regex: (.+)
  - source_labels: [__meta_kubernetes_namespace]
    target_label: namespace
  - source_labels: [__meta_kubernetes_pod_name]
    target_label: pod
  - source_labels: [__meta_kubernetes_pod_name]
    target_label: instance
  - action: labelmap
    regex: __meta_kubernetes_pod_label_(.+)
`

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	d, _ := makeDiscovery(RolePod, NamespaceDiscovery{})
	events := make(chan watch.Event, 256)
	watcher := watch.NewProxyWatcher(events)
	informer := d.newIndexedPodsInformer(&cache.ListWatch{
		ListWithContextFunc: func(context.Context, metav1.ListOptions) (k8sruntime.Object, error) {
			return podList.DeepCopy(), nil
		},
		WatchFuncWithContext: func(context.Context, metav1.ListOptions) (watch.Interface, error) {
			return watcher, nil
		},
	})
	if !trim {
		require.NoError(t, informer.SetTransform(nil))
	}
	discoverer := NewPod(d.logger, informer, nil, nil, nil, nil, false, false, false, d.metrics.eventCount)
	groups := make(chan []*targetgroup.Group)
	informerDone, discoveryDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(informerDone)
		informer.RunWithContext(ctx)
	}()
	go func() {
		defer close(discoveryDone)
		discoverer.Run(ctx, groups)
	}()
	defer func() {
		cancel()
		<-informerDone
		<-discoveryDone
	}()

	collect := func(generation string) []*targetgroup.Group {
		bySource := make(map[string]*targetgroup.Group, podCount)
		for len(bySource) < podCount {
			select {
			case got := <-groups:
				for _, group := range got {
					require.Equal(t, model.LabelValue(generation), group.Labels["__meta_kubernetes_pod_label_generation"])
					bySource[group.Source] = group
				}
			case <-ctx.Done():
				t.Fatalf("received %d of %d discovery groups for generation %s: %v", len(bySource), podCount, generation, ctx.Err())
			}
		}
		all := make([]*targetgroup.Group, 0, len(bySource))
		for _, group := range bySource {
			all = append(all, group)
		}
		return all
	}
	initial := collect("0")

	store := teststorage.New(t)
	defer store.Close()
	cfg, err := config.Load(cfgYAML, d.logger)
	require.NoError(t, err)
	manager, err := scrape.NewManager(&scrape.Options{
		DiscoveryReloadOnStartup: true,
		DiscoveryReloadInterval:  model.Duration(25 * time.Millisecond),
	}, d.logger, nil, store, nil, prometheus.NewRegistry())
	require.NoError(t, err)
	require.NoError(t, manager.ApplyConfig(cfg))
	targets := make(chan map[string][]*targetgroup.Group, 1)
	targets <- map[string][]*targetgroup.Group{"kubernetes-pods": initial}
	managerDone := make(chan error, 1)
	go func() { managerDone <- manager.Run(targets) }()
	defer func() {
		manager.Stop()
		require.NoError(t, <-managerDone)
	}()

	waitForScrapes := func(generation string) {
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			active := manager.TargetsActive()["kubernetes-pods"]
			require.Len(c, active, len(wantPods))
			builder := labels.NewBuilder(labels.EmptyLabels())
			for _, target := range active {
				require.Equal(c, generation, target.Labels(builder).Get("generation"))
				require.Equal(c, scrape.HealthGood, target.Health(), "target %s: %v", target.URL(), target.LastError())
			}
		}, 15*time.Second, 50*time.Millisecond)
	}
	waitForScrapes("0")
	for round := 1; round <= updateRounds; round++ {
		generation := strconv.Itoa(round)
		for i := range podList.Items {
			pod := podList.Items[i].DeepCopy()
			pod.ResourceVersion = generation
			pod.Labels["generation"] = generation
			// Model the fresh backing storage allocated when decoding a watch event.
			pod.Spec.Containers[0].Env[0].Value = strings.Clone(pod.Spec.Containers[0].Env[0].Value)
			select {
			case events <- watch.Event{Type: watch.Modified, Object: pod}:
			case <-ctx.Done():
				t.Fatalf("feeding generation %s: %v", generation, ctx.Err())
			}
		}
		targets <- map[string][]*targetgroup.Group{"kubernetes-pods": collect(generation)}
		waitForScrapes(generation)
	}

	result := make(map[string]string, len(wantPods))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		querier, err := store.Querier(0, math.MaxInt64)
		require.NoError(c, err)
		defer querier.Close()
		series := querier.Select(ctx, false, nil,
			labels.MustNewMatcher(labels.MatchEqual, model.MetricNameLabel, "pod_e2e_test_metric"),
			labels.MustNewMatcher(labels.MatchEqual, "generation", strconv.Itoa(updateRounds)),
		)
		for series.Next() {
			ls := series.At().Labels()
			result[ls.Get("pod")] = ls.String()
		}
		require.NoError(c, series.Err())
		require.Equal(c, len(wantPods), len(result), "stored series for final generation")
	}, 10*time.Second, 50*time.Millisecond)
	for name := range wantPods {
		require.Contains(t, result, name)
	}
	var mem runtime.MemStats
	if _, benchmarking := t.(*testing.B); benchmarking {
		runtime.GC()
		runtime.ReadMemStats(&mem)
	}
	return result, mem.HeapAlloc
}
