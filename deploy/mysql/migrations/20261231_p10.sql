-- P10 已有库升级脚本（2026-12-31）

-- Istio VirtualService/DestinationRule 页面默认开启（对应 Rancher v2.11 默认值）。
UPDATE `system_features`
SET data = JSON_SET(data, '$.value', true, '$.default', true)
WHERE name = 'istio-virtual-service-ui';
