// Типизированный клиент HTTP API подсистемы безопасности и Audit Trail (Этап 1).

export interface DevAccount {
  id: string;
  login: string;
  full_name: string;
  roles: string[];
  department: string;
}

export interface Principal {
  id: string;
  login: string;
  full_name: string;
  roles: string[];
  permissions: string[];
  auth_time: string;
}

export interface DevSessionResponse {
  access_jwt: string;
  token_type: string;
  expires_in: number;
  principal: Principal;
}

export interface AuditRecord {
  seq: number;
  occurred_at: string;
  actor_guid: string;
  actor_login: string;
  actor_role: string;
  terminal_id: string;
  client_ip: string;
  entity_type: string;
  entity_id: string;
  action: string;
  reason?: string;
  prev_hash: string;
  record_hash: string;
  signature: string;
  key_version: string;
  crypto_provider: string;
  external_anchor_ref?: string;
}

export interface AuditListResponse {
  items: AuditRecord[];
  total: number;
  limit: number;
  offset: number;
}

export interface AuditVerifyReport {
  valid: boolean;
  checked_records: number;
  first_corrupted_seq?: number;
  failure_reason?: string;
  head_hash: string;
  verified_at_utc: string;
}

export type SignatureMeaning = "PERFORMED_BY" | "VERIFIED_BY" | "APPROVED_BY" | "RELEASED_BY";

export interface SignatureRecord {
  id: string;
  signer_id: string;
  signer_full_name: string;
  signer_role: string;
  meaning: SignatureMeaning;
  reason: string;
  entity_type: string;
  entity_id: string;
  payload_hash: string;
  signed_at_utc: string;
  signature: string;
  key_version: string;
  parent_signature_id?: string;
  audit_record_id: number;
}

export interface ApiErrorBody {
  code?: string;
  message?: string;
}

async function parseResponse<T>(resp: Response): Promise<T> {
  const text = await resp.text();
  const data = text ? (JSON.parse(text) as T & ApiErrorBody) : ({} as T & ApiErrorBody);
  if (!resp.ok) {
    const code = data.code ? "[" + data.code + "] " : "";
    throw new Error(code + (data.message ?? "Ошибка запроса: HTTP " + resp.status));
  }
  return data;
}

function authHeaders(jwt: string): HeadersInit {
  return {
    Authorization: "Bearer " + jwt,
    "Content-Type": "application/json",
    "X-Terminal-ID": "mes-ui-dev",
  };
}

export async function fetchDevAccounts(): Promise<DevAccount[]> {
  const resp = await fetch("/api/v1/auth/dev-accounts");
  const data = await parseResponse<{ accounts: DevAccount[] }>(resp);
  return data.accounts ?? [];
}

export async function issueDevSession(login: string, freshAuth = true): Promise<DevSessionResponse> {
  const resp = await fetch("/api/v1/auth/dev-token", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ login, fresh_auth: freshAuth }),
  });
  return parseResponse<DevSessionResponse>(resp);
}

export async function fetchCurrentPrincipal(jwt: string): Promise<Principal> {
  const resp = await fetch("/api/v1/auth/me", { headers: authHeaders(jwt) });
  return parseResponse<Principal>(resp);
}

export async function fetchAuditRecords(
  jwt: string,
  filters: { entityType?: string; actorId?: string; action?: string; limit?: number },
): Promise<AuditListResponse> {
  const params = new URLSearchParams();
  if (filters.entityType) params.set("entity_type", filters.entityType);
  if (filters.actorId) params.set("actor_id", filters.actorId);
  if (filters.action) params.set("action", filters.action);
  params.set("limit", String(filters.limit ?? 50));
  const resp = await fetch("/api/v1/audit?" + params.toString(), { headers: authHeaders(jwt) });
  return parseResponse<AuditListResponse>(resp);
}

export async function verifyAuditChain(jwt: string): Promise<AuditVerifyReport> {
  const resp = await fetch("/api/v1/audit/verify", { headers: authHeaders(jwt) });
  return parseResponse<AuditVerifyReport>(resp);
}

export async function fetchSignatures(jwt: string): Promise<SignatureRecord[]> {
  const resp = await fetch("/api/v1/esign", { headers: authHeaders(jwt) });
  const data = await parseResponse<{ items: SignatureRecord[] }>(resp);
  return data.items ?? [];
}

export async function createSignature(
  jwt: string,
  payload: {
    entity_type: string;
    entity_id: string;
    meaning: SignatureMeaning;
    reason: string;
    payload: string;
    reauth_confirmed: boolean;
  },
): Promise<SignatureRecord> {
  const resp = await fetch("/api/v1/esign/sign", {
    method: "POST",
    headers: authHeaders(jwt),
    body: JSON.stringify(payload),
  });
  return parseResponse<SignatureRecord>(resp);
}

export async function createCosignature(
  jwt: string,
  payload: {
    parent_signature_id: string;
    meaning: SignatureMeaning;
    reason: string;
    reauth_confirmed: boolean;
  },
): Promise<SignatureRecord> {
  const resp = await fetch("/api/v1/esign/cosign", {
    method: "POST",
    headers: authHeaders(jwt),
    body: JSON.stringify(payload),
  });
  return parseResponse<SignatureRecord>(resp);
}
