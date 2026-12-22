import { useEffect, useState } from "react";
import { Principal } from "./api";
import EBRPanel from "./EBRPanel";
import EquipmentPanel from "./EquipmentPanel";
import IntegrationsPanel from "./IntegrationsPanel";
import InventoryPanel from "./InventoryPanel";
import RecipesPanel from "./RecipesPanel";
import ReportsPanel from "./ReportsPanel";
import SecurityPanel from "./SecurityPanel";
import WeighDispensePanel from "./WeighDispensePanel";

interface Module {
  id: string;
  title: string;
  description: string;
}

const MODULES: Module[] = [
  { id: "security", title: "Безопасность и Audit Trail", description: "Доменная аутентификация OIDC/AD, матрица RBAC, неизменяемый Audit Trail и электронные подписи 21 CFR Part 11" },
  { id: "equipment", title: "Оборудование и помещения", description: "Иерархия ISA-95, статусы чистоты, таймеры CHT/DHT, Hard-Gated Line Clearance, поверки, eLogbook" },
  { id: "recipes", title: "Рецептуры MBR", description: "Жизненный цикл ISA-88, модульные строительные блоки, компенсация активности АФС (Potency Compensation)" },
  { id: "inventory", title: "Движение сырья", description: "Партии и тарные места (HU), статусы качества QA, автоматический подбор FEFO, прослеживаемость Genealogy" },
  { id: "wd", title: "Weigh & Dispense", description: "Fail-Closed взвешивание по MT-SICS/SBI, Potency Compensation, FEFO, правило «четырёх глаз» и печать ZPL" },
  { id: "ebr", title: "eBR Execution и RBE", description: "Электронный маршрутный лист (eBR), контроль IPC, автоматические отклонения (Deviations/CAPA), RBE и выпуск серии QA" },
  { id: "integrations", title: "Интеграции (ERP / LIMS / МДЛП)", description: "Подключаемые адаптеры ERP / SAP EWM, LIMS и «Честный ЗНАК» / МДЛП, автономные симуляторы (вне PROD) и журнал обменов" },
  { id: "reports", title: "Регламентная отчётность GMP", description: "Подписанное сводное досье серии eBR (SHA-256 + HTML), прослеживаемость Genealogy, реестр отклонений и экспорт Audit Trail" },
];

type Health = "unknown" | "ok" | "down";

export default function App() {
  const [active, setActive] = useState<string>(MODULES[0].id);
  const [health, setHealth] = useState<Health>("unknown");
  const [sessionJwt, setSessionJwt] = useState<string>("");
  const [principal, setPrincipal] = useState<Principal | null>(null);

  useEffect(() => {
    const ctrl = new AbortController();
    fetch("/api/healthz", { signal: ctrl.signal })
      .then((r) => setHealth(r.ok ? "ok" : "down"))
      .catch(() => setHealth("down"));
    return () => ctrl.abort();
  }, []);

  const current = MODULES.find((m) => m.id === active) ?? MODULES[0];
  const healthText = health === "ok" ? "MES Core доступен" : health === "down" ? "MES Core недоступен" : "Проверка…";

  return (
    <div className="layout">
      <header className="header">
        <h1>MES_Pharma</h1>
        <div style={{ display: "flex", gap: "0.75rem", alignItems: "center" }}>
          {principal && <span className="status status-ok">{principal.login} ({principal.roles.join(", ")})</span>}
          <span className={"status status-" + health}>{healthText}</span>
        </div>
      </header>
      <nav className="nav" aria-label="Модули MVP">
        {MODULES.map((m) => (
          <button key={m.id} className={m.id === active ? "nav-item active" : "nav-item"} onClick={() => setActive(m.id)}>
            {m.title}
          </button>
        ))}
      </nav>
      <main className="content">
        <h2>{current.title}</h2>
        <p>{current.description}</p>
        {current.id === "security" ? (
          <SecurityPanel
            initialJwt={sessionJwt}
            initialPrincipal={principal}
            onSessionChange={(jwt, p) => {
              setSessionJwt(jwt);
              setPrincipal(p);
            }}
          />
        ) : current.id === "equipment" ? (
          <EquipmentPanel sessionJwt={sessionJwt} />
        ) : current.id === "recipes" ? (
          <RecipesPanel sessionJwt={sessionJwt} />
        ) : current.id === "inventory" ? (
          <InventoryPanel sessionJwt={sessionJwt} principal={principal} />
        ) : current.id === "wd" ? (
          <WeighDispensePanel sessionJwt={sessionJwt} />
        ) : current.id === "ebr" ? (
          <EBRPanel sessionJwt={sessionJwt} principal={principal} />
        ) : current.id === "integrations" ? (
          <IntegrationsPanel sessionJwt={sessionJwt} />
        ) : (
          <ReportsPanel sessionJwt={sessionJwt} />
        )}
      </main>
    </div>
  );
}
