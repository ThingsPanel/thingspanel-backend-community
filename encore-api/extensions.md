# Optional notification v1 extensions (proposed, not implemented)

Only signed catalog `ui.validateBinding=true` / `ui.queryReceipt=true` enables these calls. Strict base v1 manifest remains unchanged.

POST /v1/validate-binding request: `{api_version:"1.0",tenant_id,instance_id,config_version,config,recipient,content}`. `config` is the decrypted account object, scoped to that instance; recipient/content use existing send v1 types. Response uses existing PluginValidateResultV1 `{valid,errors:[{field,code,message}]}`. Must be read-only, must never send a message, and failure blocks publishing the binding. Core must not call it when undeclared.

POST /v1/query-receipt request: `{api_version:"1.0",delivery_id,provider_message_id,sent_at,recipient,config}`. Config is the full account object with secrets; recipient is existing v1 Recipient. Response 204 means no terminal result; 200 returns existing strict PluginReceiptV1. Event delivery ID and provider message ID must match the leased accepted delivery. Failed queries retry only the read, never send. Generic queries must not be claimed by the legacy SMS poller. Existing Aliyun SMS request remains unchanged for compatibility.

Implementation status: generic catalog/install, binding fixed recipient and configured template allowlist are implemented. Both optional HTTP calls and generic receipt claiming remain unimplemented; this document does not advertise production support.
