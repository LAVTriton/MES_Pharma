// Типизированный клиент HTTP API производственных модулей Этапа 2 (Оборудование, Рецептуры MBR, Сырьё и FEFO).

export interface Room {
  id: string;
  site_code: string;
  area_code: string;
  code: string;
  name: string;
  clean_class: string;
  status: string;
  clean_hold_until?: string;
  dirty_hold_until?: string;
  cleared_for_batch?: string;
  updated_at: string;
}

export interface EquipmentItem {
  id: string;
  room_id: string;
  code: string;
  name: string;
  kind: string;
  manufacturer?: string;
  serial_number?: string;
  status: string;
  clean_hold_until?: string;
  dirty_hold_until?: string;
  last_calibration_at?: string;
  calibration_due_at?: string;
  cleared_for_batch?: string;
  updated_at: string;
}

export interface ReadinessResult {
  ready: boolean;
  equipment_id: string;
  room_id: string;
  batch_number: string;
  checked_at: string;
  reasons?: string[];
}

export interface LogbookEntry {
  seq: number;
  occurred_at: string;
  target_type: string;
  target_id: string;
  batch_number?: string;
  event_type: string;
  old_status?: string;
  new_status?: string;
  actor_login: string;
  actor_role: string;
  details?: Record<string, string>;
  audit_record_id: number;
}

export interface BuildingBlock {
  sequence: number;
  code: string;
  type: string;
  title: string;
  material_code?: string;
  potency_adjusted?: boolean;
  potency_basis?: string;
  tolerance: {
    nominal_mg: number;
    tolerance_pct?: number;
    tolerance_abs_mg?: number;
    display_unit: string;
    require_four_eyes: boolean;
  };
}

export interface MasterRecipe {
  id: string;
  code: string;
  product_code: string;
  product_name: string;
  dosage_form: string;
  version_major: number;
  version_minor: number;
  status: string;
  blocks: BuildingBlock[];
  created_by: string;
  approved_by?: string;
  approved_at?: string;
}

export interface PotencyResult {
  target_active_mg: number;
  effective_potency_factor: number;
  compensated_mass_mg: number;
  min_mass_mg: number;
  max_mass_mg: number;
  tolerance_mg: number;
  potency_basis: string;
  assay_percent: number;
  moisture_percent: number;
  formula: string;
}

export interface MaterialLot {
  id: string;
  material_code: string;
  material_name: string;
  supplier_lot: string;
  internal_lot: string;
  quality_status: "QUARANTINE" | "APPROVED" | "REJECTED" | "EXPIRED";
  coa: {
    number: string;
    assay_percent: number;
    moisture_percent: number;
    potency_basis: string;
  };
  manufactured_at: string;
  expiry_date: string;
  status_changed_by?: string;
}

export interface HandlingUnit {
  id: string;
  hu_code: string;
  sscc?: string;
  gtin?: string;
  lot_id: string;
  material_code: string;
  quantity_mg: number;
  initial_quantity_mg: number;
  storage_zone: string;
}

export interface FEFOResult {
  material_code: string;
  requested_mg: number;
  allocated_mg: number;
  items: {
    hu_id: string;
    hu_code: string;
    lot_id: string;
    internal_lot: string;
    expiry_date: string;
    allocated_mg: number;
    available_mg: number;
  }[];
}

export interface GenealogyReport {
  query_type: string;
  query_id: string;
  related_batches: string[];
  related_lots: string[];
  related_hus: string[];
  movements: {
    seq: number;
    occurred_at: string;
    type: string;
    hu_code: string;
    internal_lot: string;
    batch_number?: string;
    quantity_mg: number;
    balance_after_mg: number;
    actor_login: string;
    reason: string;
  }[];
}

interface ApiErr {
  code?: string;
  message?: string;
}

function headers(jwt: string): HeadersInit {
  return {
    Authorization: "Bearer " + jwt,
    "Content-Type": "application/json",
    "X-Terminal-ID": "mes-ui-dev",
  };
}

async function parseJson<T>(resp: Response): Promise<T> {
  const text = await resp.text();
  const data = text ? (JSON.parse(text) as T & ApiErr) : ({} as T & ApiErr);
  if (!resp.ok) {
    const code = data.code ? "[" + data.code + "] " : "";
    throw new Error(code + (data.message ?? "Ошибка HTTP " + resp.status));
  }
  return data;
}

export async function fetchRooms(jwt: string): Promise<Room[]> {
  const data = await parseJson<{ items: Room[] }>(await fetch("/api/v1/equipment/rooms", { headers: headers(jwt) }));
  return data.items ?? [];
}

export async function fetchEquipment(jwt: string): Promise<EquipmentItem[]> {
  const data = await parseJson<{ items: EquipmentItem[] }>(await fetch("/api/v1/equipment", { headers: headers(jwt) }));
  return data.items ?? [];
}

export async function checkEquipmentReadiness(jwt: string, equipmentId: string, batchNumber: string): Promise<ReadinessResult> {
  const resp = await fetch("/api/v1/equipment/" + encodeURIComponent(equipmentId) + "/readiness?batch_number=" + encodeURIComponent(batchNumber), {
    headers: headers(jwt),
  });
  const text = await resp.text();
  const data = text ? (JSON.parse(text) as ReadinessResult & ApiErr) : ({} as ReadinessResult & ApiErr);
  if (resp.status === 200 || resp.status === 409) {
    return data;
  }
  throw new Error(data.message ?? "Ошибка проверки допуска: HTTP " + resp.status);
}

export async function fetchEquipmentLogbook(jwt: string, equipmentId: string): Promise<LogbookEntry[]> {
  const data = await parseJson<{ items: LogbookEntry[] }>(
    await fetch("/api/v1/equipment/" + encodeURIComponent(equipmentId) + "/elogbook", { headers: headers(jwt) }),
  );
  return data.items ?? [];
}

export async function fetchRecipes(jwt: string): Promise<MasterRecipe[]> {
  const data = await parseJson<{ items: MasterRecipe[] }>(await fetch("/api/v1/recipes", { headers: headers(jwt) }));
  return data.items ?? [];
}

export async function calculatePotency(
  jwt: string,
  recipeId: string,
  payload: {
    target_active_mg: number;
    assay_percent: number;
    moisture_percent: number;
    potency_basis: string;
    tolerance_pct: number;
  },
): Promise<PotencyResult> {
  return parseJson<PotencyResult>(
    await fetch("/api/v1/recipes/" + encodeURIComponent(recipeId) + "/potency-calc", {
      method: "POST",
      headers: headers(jwt),
      body: JSON.stringify(payload),
    }),
  );
}

export async function fetchLots(jwt: string): Promise<MaterialLot[]> {
  const data = await parseJson<{ items: MaterialLot[] }>(await fetch("/api/v1/inventory/lots", { headers: headers(jwt) }));
  return data.items ?? [];
}

export async function fetchHandlingUnits(jwt: string): Promise<HandlingUnit[]> {
  const data = await parseJson<{ items: HandlingUnit[] }>(await fetch("/api/v1/inventory/hus", { headers: headers(jwt) }));
  return data.items ?? [];
}

export async function allocateFEFO(jwt: string, materialCode: string, requiredMg: number): Promise<FEFOResult> {
  return parseJson<FEFOResult>(
    await fetch("/api/v1/inventory/fefo-allocate", {
      method: "POST",
      headers: headers(jwt),
      body: JSON.stringify({ material_code: materialCode, required_mg: requiredMg }),
    }),
  );
}

export async function changeLotQualityStatus(
  jwt: string,
  lotId: string,
  payload: { status: "QUARANTINE" | "APPROVED" | "REJECTED" | "EXPIRED"; reason: string; reauth_confirmed: boolean },
): Promise<MaterialLot> {
  return parseJson<MaterialLot>(
    await fetch("/api/v1/inventory/lots/" + encodeURIComponent(lotId) + "/quality-status", {
      method: "POST",
      headers: headers(jwt),
      body: JSON.stringify(payload),
    }),
  );
}

export async function fetchGenealogy(jwt: string, params: { batchNumber?: string; lotId?: string }): Promise<GenealogyReport> {
  const q = new URLSearchParams();
  if (params.batchNumber) q.set("batch_number", params.batchNumber);
  if (params.lotId) q.set("lot_id", params.lotId);
  return parseJson<GenealogyReport>(await fetch("/api/v1/inventory/genealogy?" + q.toString(), { headers: headers(jwt) }));
}
