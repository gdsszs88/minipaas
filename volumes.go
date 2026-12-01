package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
)

// appVolume 是一个工作负载实际挂载的持久卷。
type appVolume struct {
	ClaimName string
	MountPath string
}

// volumeCache 缓存「命名空间/工作负载 → 持久卷」的采集结果。
//
// 应用列表每渲染一次都要用这份数据，而采集要连 SSH 跑一次 kubectl，
// 所以按 TTL 缓存；采集失败时继续沿用上一份并置 verified=false，
// 让界面把卷状态显示成「未知」而不是误报「未挂卷」——误报会让人以为
// 数据没有持久化，比不显示更危险。
type volumeCache struct {
	mu    sync.Mutex
	at    time.Time
	data  map[string]appVolume
	ready bool
}

const volumeCacheTTL = 45 * time.Second

type kubeVolumeList struct {
	Items []struct {
		Metadata struct {
			Name      string `json:"name"`
			Namespace string `json:"namespace"`
		} `json:"metadata"`
		Spec struct {
			Template struct {
				Spec struct {
					Volumes []struct {
						Name                  string `json:"name"`
						PersistentVolumeClaim *struct {
							ClaimName string `json:"claimName"`
						} `json:"persistentVolumeClaim"`
					} `json:"volumes"`
					Containers []struct {
						VolumeMounts []struct {
							Name      string `json:"name"`
							MountPath string `json:"mountPath"`
						} `json:"volumeMounts"`
					} `json:"containers"`
				} `json:"spec"`
			} `json:"template"`
		} `json:"spec"`
	} `json:"items"`
}

// parseVolumeList 把 kubectl 返回的 Deployment 列表解析成 key → 卷。
// key 用「命名空间/工作负载名」，这样原生管理的应用（minipaas-apps）
// 和已接管的现有服务（各自独立命名空间）能用同一张表查询。
func parseVolumeList(raw string) map[string]appVolume {
	result := map[string]appVolume{}
	var list kubeVolumeList
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return result
	}
	for _, item := range list.Items {
		key := item.Metadata.Namespace + "/" + item.Metadata.Name
		mounts := map[string]string{}
		for _, container := range item.Spec.Template.Spec.Containers {
			for _, mount := range container.VolumeMounts {
				mounts[mount.Name] = mount.MountPath
			}
		}
		for _, volume := range item.Spec.Template.Spec.Volumes {
			if volume.PersistentVolumeClaim == nil || strings.TrimSpace(volume.PersistentVolumeClaim.ClaimName) == "" {
				continue
			}
			result[key] = appVolume{ClaimName: volume.PersistentVolumeClaim.ClaimName, MountPath: mounts[volume.Name]}
			break
		}
	}
	return result
}

// collectVolumes 并发向每台服务器取一次工作负载挂载情况。
// 任何一台失败都只影响那台服务器对应的应用（它们的卷状态显示为未知）。
func (a *API) collectVolumes(ctx context.Context) (map[string]appVolume, bool) {
	state := a.store.Snapshot()
	if len(state.Servers) == 0 {
		return map[string]appVolume{}, true
	}
	const command = `k3s kubectl get deployment -A -o json 2>/dev/null || echo '{"items":[]}'`
	type result struct {
		items map[string]appVolume
		ok    bool
	}
	results := make([]result, len(state.Servers))
	var wg sync.WaitGroup
	for i, server := range state.Servers {
		wg.Add(1)
		go func(index int, item Server) {
			defer wg.Done()
			key, err := a.secrets.Decrypt(item.Credential)
			if err != nil {
				return
			}
			runCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			client := RemoteClient{Server: item, PrivateKey: key}
			out, err := client.run(runCtx, command, 7*time.Second)
			if err != nil || !strings.Contains(out, "{") {
				return
			}
			results[index] = result{items: parseVolumeList(out), ok: true}
		}(i, server)
	}
	wg.Wait()
	merged := map[string]appVolume{}
	allOK := true
	for _, item := range results {
		if !item.ok {
			allOK = false
			continue
		}
		for key, volume := range item.items {
			merged[key] = volume
		}
	}
	return merged, allOK
}

// appVolumes 返回缓存的卷表，第二个返回值表示这次数据是否可信。
func (a *API) appVolumes(ctx context.Context) (map[string]appVolume, bool) {
	a.volumeCache.mu.Lock()
	defer a.volumeCache.mu.Unlock()
	if a.volumeCache.ready && time.Since(a.volumeCache.at) < volumeCacheTTL {
		return a.volumeCache.data, true
	}
	data, ok := a.collectVolumes(ctx)
	if data == nil {
		return a.volumeCache.data, false
	}
	if ok || !a.volumeCache.ready {
		a.volumeCache.data, a.volumeCache.at, a.volumeCache.ready = data, time.Now(), true
	}
	return data, ok
}

// volumeFor 查出某个应用工作负载上的持久卷。
func volumeFor(volumes map[string]appVolume, app App, workload string) (appVolume, bool) {
	namespace := strings.TrimSpace(app.Namespace)
	if namespace == "" {
		namespace = "minipaas-apps"
	}
	if app.ManagedMode == "adopted" && strings.TrimSpace(app.Workload) != "" {
		workload = app.Workload
	}
	volume, ok := volumes[namespace+"/"+workload]
	return volume, ok
}
