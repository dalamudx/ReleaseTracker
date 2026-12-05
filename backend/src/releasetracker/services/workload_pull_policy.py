"""A binding may opt in to changing a workload's explicit Never pull policy."""


def check_pull_override(target_ref, workload, service):
    spec = workload.get("api_spec") or workload.get("spec") or {}
    containers = ((spec.get("template") or {}).get("spec") or {}).get("containers") or []
    container = next((item for item in containers if item.get("name") == service), None)
    if container is None:
        raise ValueError("Kubernetes container pull policy is unavailable")
    policy = container.get("imagePullPolicy", container.get("image_pull_policy"))
    if policy == "Never" and target_ref.get("allow_never_pull_override") is not True:
        raise ValueError(
            "Refreshing this tag would change imagePullPolicy from Never to Always; enable the override in the executor binding first"
        )
