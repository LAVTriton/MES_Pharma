import { useEffect, useState } from "react";

interface Module {
  id: string;
  title: string;
  description: string;
}

const MODULES: Module[] = [
  { id: "equipment", title: "Оборудование и помещения", description: "Статусы чистоты, CHT/DHT, Line Clearance, поверки, eLogbook" },
  { id: "recipes", title: "Рецептуры MBR", description: "Жизненный цикл ISA-88, модульные блоки, компенсация активности АФС" },
  { id: "inventory", title: "Движение сырья", description: "Партии и тарные места, статусы качества, FEFO" },
  { id: "wd", title: "Weigh & Dispense", description: "Сканирование GS1, приём стабильного веса, двойная подпись" },
  { id: "labels", title: "Печать этикеток", description: "Этикетки тарных мест DataMatrix / Code128, печать over TLS" },
  { id: "reports", title: "Отчёты RBE", description: "Промежуточный отчёт стадии по принципу Review by Exception" },
];

type Health = "unknown" | "ok" | "down";

export default function App() {
  const [active, setActive] = useState<string>(MODULES[0].id);
  const [health, setHealth] = useState<Health>("unknown");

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
        <span className={"status status-" + health}>{healthText}</span>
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
        <p className="note">Этап 0: каркас клиентского приложения. Функциональность модулей реализуется на последующих этапах.</p>
      </main>
    </div>
  );
}
