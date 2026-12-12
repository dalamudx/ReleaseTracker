import i18n from "./config"

// This namespace is loaded only by the executor/tasks routes.
i18n.addResourceBundle("en", "versionPolicy", {
    label: "Automatic version limit", all: "Allow major upgrades", minor: "Minor and patch only", patch: "Patch only",
    hint: "Updates outside this range and prereleases need approval. Downgrades and unknown versions always need approval, even for manual updates. Helm uses chart versions.",
    rulesChanged: "Version rules changed. This task will be superseded. Request the update again.",
    downgrade: "The target version is older. Approval authorizes a downgrade.",
    unknown: "The versions cannot be compared. Verify the target artifact before approving.",
    approval: "This update exceeds the version limit, or the current or target version could not be verified.",
})
i18n.addResourceBundle("zh", "versionPolicy", {
    label: "自动升级版本限制", all: "允许跨主版本升级", minor: "仅次版本和补丁", patch: "仅补丁",
    hint: "超出范围时需要审批，预发布版也需审批。降级或版本未知时，手动更新也需审批。Helm 按 Chart 版本判断。",
    rulesChanged: "版本规则已变更，此任务将失效。请重新发起更新。",
    downgrade: "目标版本较低，批准后将降级。",
    unknown: "无法比较版本，请先核对目标制品。",
    approval: "升级超出版本限制，或无法核实当前版本或目标版本。"
})
