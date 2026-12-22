export interface SystemStatus {
  system: string;
  mode: string;
  configured: boolean;
  state: string;
}

export interface IntegrationStatus {
  env: string;
  mode: "LIVE" | "SIMULATOR";
  hub_url?: string;
  systems: SystemStatus[];
}

export interface IntegrationEvent {
  id: number;
  direction: string;
  system: string;
  operation: string;
  idempotency_key?: string;
  correlation_id?: string;
  status: string;
  summary: string;
  error_message?: string;
  actor_login: string;
  created_at: string;
}

export interface ProductionOrder {
  order_id: string;
  batch_number: string;
  product_code: string;
  product_name: string;
  recipe_code: string;
  planned_size_mg: number;
  unit: string;
  status: string;
  planned_start_at: string;
}

export interface ERPTransactionAck {
  erp_document_id: string;
  status: string;
  idempotent_replay: boolean;
  posted_at: string;
}

export interface CertificateOfAnalysis {
  coa_number: string;
  lot_number: string;
  material_code: string;
  assay_percent: number;
  moisture_percent: number;
  decision: string;
  oos_reason?: string;
  analyst: string;
  approved_at: string;
}

export interface SerializationCode {
  sgtin: string;
  gtin: string;
  serial_number: string;
  batch_number: string;
  status: string;
  parent_sscc?: string;
  container_level?: string;
}

export interface OrderCodesResult {
  order_id: string;
  gtin: string;
  batch_number: string;
  codes: SerializationCode[];
  idempotent_replay: boolean;
  issued_at: string;
}

export interface AggregationResult {
  document_id: string;
  parent_sscc: string;
  container_level: string;
  aggregated_count: number;
  idempotent_replay: boolean;
  processed_at: string;
}

export interface BatchDossierSummary {
  id: string;
  report_type: string;
  batch_id: string;
  batch_number: string;
  payload_sha256: string;
  signature_b64: string;
  crypto_algorithm: string;
  crypto_key_version: string;
  generated_by: string;
  audit_record_id: number;
  generated_at: string;
}

export interface DeviationGMPReport {
  id: string;
  total_deviations: number;
  open_deviations: number;
  closed_deviations: number;
  open_blocking_deviations: number;
  by_severity: Record<string, number>;
  payload_sha256: string;
  generated_at: string;
}

export interface AuditExportReport {
  id: string;
  total: number;
  verification: {
    valid: boolean;
    checked_records: number;
    broken_at_seq?: number;
    reason?: string;
  };
  payload_sha256: string;
  generated_at: string;
}

interface ApiErr {
  code?: string;
  message?: string;
}

function authHeaders(jwt: string): HeadersInit {
  return {
    Authorization: "Bearer " + jwt,
    "Content-Type": "application/json",
  };
}

async function parseJson<T>(resp: Response): Promise<T> {
  const text = await resp.text();
  const data = text ? (JSON.parse(text) as T & ApiErr) : ({} as T & ApiErr);
  if (!resp.ok) {
    throw new Error(data.message ?? "Ошибка API: HTTP " + resp.status);
  }
  return data;
}

export async function fetchIntegrationStatus(jwt: string): Promise<IntegrationStatus> {
  return parseJson<IntegrationStatus>(await fetch("/api/v1/integrations/status", { headers: authHeaders(jwt) }));
}

export async function fetchIntegrationEvents(jwt: string, system = ""): Promise<IntegrationEvent[]> {
  const q = system ? "?system=" + encodeURIComponent(system) : "";
  const data = await parseJson<{ items: IntegrationEvent[] }>(
    await fetch("/api/v1/integrations/events" + q, { headers: authHeaders(jwt) }),
  );
  return data.items ?? [];
}

export async function fetchERPOrders(jwt: string): Promise<ProductionOrder[]> {
  const data = await parseJson<{ items: ProductionOrder[] }>(
    await fetch("/api/v1/integrations/erp/orders", { headers: authHeaders(jwt) }),
  );
  return data.items ?? [];
}

export async function confirmBatchToERP(
  jwt: string,
  payload: {
    idempotency_key: string;
    order_id: string;
    batch_number: string;
    product_code: string;
    yield_mg: number;
    decision: string;
  },
): Promise<ERPTransactionAck> {
  return parseJson<ERPTransactionAck>(
    await fetch("/api/v1/integrations/erp/confirm-batch", {
      method: "POST",
      headers: authHeaders(jwt),
      body: JSON.stringify(payload),
    }),
  );
}

export async function fetchLIMSCoA(jwt: string, lotNumber: string): Promise<CertificateOfAnalysis> {
  return parseJson<CertificateOfAnalysis>(
    await fetch("/api/v1/integrations/lims/coa?lot_number=" + encodeURIComponent(lotNumber), {
      headers: authHeaders(jwt),
    }),
  );
}

export async function orderSerializationCodes(
  jwt: string,
  payload: { idempotency_key: string; gtin: string; batch_number: string; quantity: number },
): Promise<OrderCodesResult> {
  return parseJson<OrderCodesResult>(
    await fetch("/api/v1/integrations/serialization/order", {
      method: "POST",
      headers: authHeaders(jwt),
      body: JSON.stringify(payload),
    }),
  );
}

export async function aggregateSerializationCodes(
  jwt: string,
  payload: {
    idempotency_key: string;
    batch_number: string;
    parent_sscc: string;
    container_level: "CASE" | "PALLET";
    child_codes: string[];
  },
): Promise<AggregationResult> {
  return parseJson<AggregationResult>(
    await fetch("/api/v1/integrations/serialization/aggregate", {
      method: "POST",
      headers: authHeaders(jwt),
      body: JSON.stringify(payload),
    }),
  );
}

export async function generateBatchDossier(jwt: string, batchId: string): Promise<BatchDossierSummary> {
  return parseJson<BatchDossierSummary>(
    await fetch("/api/v1/reports/batch-dossier", {
      method: "POST",
      headers: authHeaders(jwt),
      body: JSON.stringify({ batch_id: batchId }),
    }),
  );
}

export async function fetchBatchDossiers(jwt: string): Promise<BatchDossierSummary[]> {
  const data = await parseJson<{ items: BatchDossierSummary[] }>(
    await fetch("/api/v1/reports/batch-dossier", { headers: authHeaders(jwt) }),
  );
  return data.items ?? [];
}

export async function fetchDossierHtml(jwt: string, dossierId: string): Promise<string> {
  const resp = await fetch("/api/v1/reports/batch-dossier/" + encodeURIComponent(dossierId) + "/html", {
    headers: { Authorization: "Bearer " + jwt },
  });
  if (!resp.ok) {
    throw new Error("Ошибка загрузки печатной формы досье: HTTP " + resp.status);
  }
  return resp.text();
}

export async function fetchGenealogyReport(jwt: string, batchNumber: string): Promise<unknown> {
  return parseJson<unknown>(
    await fetch("/api/v1/reports/genealogy?batch_number=" + encodeURIComponent(batchNumber), {
      headers: authHeaders(jwt),
    }),
  );
}

export async function fetchDeviationReport(jwt: string, batchId = ""): Promise<DeviationGMPReport> {
  const q = batchId ? "?batch_id=" + encodeURIComponent(batchId) : "";
  return parseJson<DeviationGMPReport>(
    await fetch("/api/v1/reports/deviations" + q, { headers: authHeaders(jwt) }),
  );
}

export async function fetchAuditExport(jwt: string): Promise<AuditExportReport> {
  return parseJson<AuditExportReport>(
    await fetch("/api/v1/reports/audit-export?limit=200", { headers: authHeaders(jwt) }),
  );
}
