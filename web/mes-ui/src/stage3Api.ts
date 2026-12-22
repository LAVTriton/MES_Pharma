export interface DispenseRecord {
  id: string;
  batch_id?: string;
  batch_number: string;
  recipe_id: string;
  step_code: string;
  material_code: string;
  lot_id: string;
  internal_lot: string;
  hu_id: string;
  hu_code: string;
  scale_id: string;
  target_active_mg: number;
  compensated_target_mg: number;
  min_mg: number;
  max_mg: number;
  net_mg: number;
  tare_mg: number;
  gross_mg: number;
  unit: string;
  stable: boolean;
  raw_frame: string;
  zpl_label: string;
  label_job_id: string;
  inventory_movement_seq: number;
  performer_id: string;
  performer_signature_id: string;
  verifier_id?: string;
  verifier_signature_id?: string;
  weighed_at: string;
}

export interface BatchOrder {
  id: string;
  batch_number: string;
  recipe_id: string;
  recipe_code: string;
  recipe_version: string;
  product_code: string;
  product_name: string;
  status: string;
  primary_equipment_id: string;
  room_id: string;
  planned_size_mg: number;
  required_steps: string[];
  required_dispense_steps: string[];
  created_by: string;
  created_at: string;
  started_at?: string;
  completed_at?: string;
  released_at?: string;
}

export interface IPCInput {
  name: string;
  numeric_value?: number;
  min?: number;
  max?: number;
  bool_value?: boolean;
  expected_bool?: boolean;
  unit?: string;
  severity?: string;
}

export interface IPCResult {
  name: string;
  actual_value: string;
  expected_spec: string;
  passed: boolean;
  severity?: string;
}

export interface StepRecord {
  id: string;
  batch_id: string;
  batch_number: string;
  sequence: number;
  step_code: string;
  block_type: string;
  title: string;
  equipment_id?: string;
  ipc_results?: IPCResult[];
  ipc_passed: boolean;
  deviation_ids?: string[];
  performer_id: string;
  performer_signature_id: string;
  verifier_id?: string;
  verifier_signature_id?: string;
  executed_at: string;
}

export interface Deviation {
  id: string;
  deviation_number: string;
  batch_id: string;
  batch_number: string;
  step_code: string;
  severity: string;
  status: string;
  category: string;
  description: string;
  detected_value?: string;
  expected_range?: string;
  opened_by: string;
  opened_at: string;
  capa_justification?: string;
  resolution_action?: string;
  resolved_by?: string;
  resolution_signature_id?: string;
  resolved_at?: string;
}

export interface RBEReport {
  batch_id: string;
  batch_number: string;
  recipe_code: string;
  recipe_version: string;
  batch_status: string;
  generated_at: string;
  total_steps: number;
  completed_steps: number;
  pending_steps: string[];
  total_dispense_steps: number;
  completed_dispense_steps: number;
  pending_dispense_steps: string[];
  total_deviations: number;
  open_deviations: number;
  open_blocking_deviations: number;
  ready_for_release: boolean;
  blocking_reasons: string[];
  deviations: Deviation[];
  step_records: StepRecord[];
  dispense_records: DispenseRecord[];
  signature_ids: string[];
}

interface ApiErr {
  code?: string;
  message?: string;
}

function headers(jwt: string): HeadersInit {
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

export async function fetchDispenseRecords(jwt: string, batchNumber = ""): Promise<DispenseRecord[]> {
  const q = batchNumber ? "?batch_number=" + encodeURIComponent(batchNumber) : "";
  const data = await parseJson<{ items: DispenseRecord[] }>(
    await fetch("/api/v1/weigh-dispense/records" + q, { headers: headers(jwt) }),
  );
  return data.items ?? [];
}

export async function executeDispense(
  jwt: string,
  payload: {
    batch_id?: string;
    batch_number: string;
    recipe_id: string;
    step_code: string;
    hu_id: string;
    scale_id: string;
    printer_id?: string;
    reason: string;
    reauth_confirmed: boolean;
    verifier_jwt?: string;
    verifier_reauth_confirmed?: boolean;
  },
): Promise<DispenseRecord> {
  return parseJson<DispenseRecord>(
    await fetch("/api/v1/weigh-dispense/dispense", {
      method: "POST",
      headers: headers(jwt),
      body: JSON.stringify(payload),
    }),
  );
}

export async function fetchBatches(jwt: string): Promise<BatchOrder[]> {
  const data = await parseJson<{ items: BatchOrder[] }>(
    await fetch("/api/v1/ebr/batches", { headers: headers(jwt) }),
  );
  return data.items ?? [];
}

export async function createBatch(
  jwt: string,
  payload: {
    batch_number: string;
    recipe_id: string;
    primary_equipment_id: string;
    planned_size_mg: number;
  },
): Promise<BatchOrder> {
  return parseJson<BatchOrder>(
    await fetch("/api/v1/ebr/batches", {
      method: "POST",
      headers: headers(jwt),
      body: JSON.stringify(payload),
    }),
  );
}

export async function startBatch(jwt: string, batchId: string, note = ""): Promise<BatchOrder> {
  return parseJson<BatchOrder>(
    await fetch("/api/v1/ebr/batches/" + encodeURIComponent(batchId) + "/start", {
      method: "POST",
      headers: headers(jwt),
      body: JSON.stringify({ note }),
    }),
  );
}

export async function executeEBRStep(
  jwt: string,
  batchId: string,
  payload: {
    step_code: string;
    ipc_inputs?: IPCInput[];
    notes?: string;
    reason: string;
    reauth_confirmed: boolean;
    verifier_jwt?: string;
    verifier_reauth_confirmed?: boolean;
  },
): Promise<{ step: StepRecord; deviations: Deviation[] }> {
  return parseJson<{ step: StepRecord; deviations: Deviation[] }>(
    await fetch("/api/v1/ebr/batches/" + encodeURIComponent(batchId) + "/steps", {
      method: "POST",
      headers: headers(jwt),
      body: JSON.stringify(payload),
    }),
  );
}

export async function fetchRBEReport(jwt: string, batchId: string): Promise<RBEReport> {
  return parseJson<RBEReport>(
    await fetch("/api/v1/ebr/batches/" + encodeURIComponent(batchId) + "/rbe", {
      headers: headers(jwt),
    }),
  );
}

export async function releaseBatch(
  jwt: string,
  batchId: string,
  payload: { decision: "RELEASED" | "REJECTED"; reason: string; reauth_confirmed: boolean },
): Promise<unknown> {
  return parseJson<unknown>(
    await fetch("/api/v1/ebr/batches/" + encodeURIComponent(batchId) + "/release", {
      method: "POST",
      headers: headers(jwt),
      body: JSON.stringify(payload),
    }),
  );
}

export async function fetchDeviations(jwt: string, batchId = ""): Promise<Deviation[]> {
  const q = batchId ? "?batch_id=" + encodeURIComponent(batchId) : "";
  const data = await parseJson<{ items: Deviation[] }>(
    await fetch("/api/v1/deviations" + q, { headers: headers(jwt) }),
  );
  return data.items ?? [];
}

export async function resolveDeviation(
  jwt: string,
  deviationId: string,
  payload: { capa_justification: string; resolution_action: string; reauth_confirmed: boolean },
): Promise<Deviation> {
  return parseJson<Deviation>(
    await fetch("/api/v1/deviations/" + encodeURIComponent(deviationId) + "/resolve", {
      method: "POST",
      headers: headers(jwt),
      body: JSON.stringify(payload),
    }),
  );
}
