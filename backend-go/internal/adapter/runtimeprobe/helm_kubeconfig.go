package runtimeprobe

import (
	"encoding/json"
	"github.com/dalamudx/ReleaseTracker/backend-go/domain/runtimeconn"
	"k8s.io/client-go/rest"
	"os"
	"slices"
)

// HelmKubeconfig reconstructs a single namespace/context from the same restricted transport material as discovery. Never pass user kubeconfig plugins, file paths or process defaults to the Helm subprocess.
func HelmKubeconfig(m runtimeconn.Material, namespace string) ([]byte, error) {
	if !label.MatchString(namespace) || len(namespace) > 63 || !slices.Contains(runtimeconn.ConfiguredNamespaces(m.Config), namespace) {
		return nil, ErrNamespace
	}
	cfg, e := kubeConfig(m, rest.InClusterConfig)
	if e != nil {
		return nil, e
	}
	if len(cfg.CAData) == 0 && cfg.CAFile != "" {
		if m.Config["in_cluster"] == true {
			cfg.CAData, e = os.ReadFile(cfg.CAFile)
		} else {
			cfg.CAData, e = readMountedCA(os.Getenv(kubeCADirEnv), cfg.CAFile)
		}
		if e != nil {
			return nil, ErrAuth
		}
	}
	cfg.CAFile = ""
	client, e := kubeClient(cfg)
	if e != nil {
		return nil, e
	}
	client.Close()
	type obj = map[string]any
	cluster := obj{"server": cfg.Host}
	if len(cfg.CAData) > 0 {
		cluster["certificate-authority-data"] = cfg.CAData
	}
	if cfg.ServerName != "" {
		cluster["tls-server-name"] = cfg.ServerName
	}
	u := obj{}
	if cfg.BearerToken != "" {
		u["token"] = cfg.BearerToken
	}
	if cfg.Username != "" {
		u["username"] = cfg.Username
		u["password"] = cfg.Password
	}
	if len(cfg.CertData) > 0 {
		u["client-certificate-data"] = cfg.CertData
		u["client-key-data"] = cfg.KeyData
	}
	return json.Marshal(obj{"apiVersion": "v1", "kind": "Config", "current-context": "bound", "clusters": []obj{{"name": "bound", "cluster": cluster}}, "users": []obj{{"name": "bound", "user": u}}, "contexts": []obj{{"name": "bound", "context": obj{"user": "bound", "cluster": "bound", "namespace": namespace}}}})
}
