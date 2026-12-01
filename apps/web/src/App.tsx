import { SystemStatus } from "./SystemStatus";

export function App() {
  return (
    <div className="app">
      <header className="app-header">
        <h1>Timetrack</h1>
        <p>Lançamento de horas por calendário</p>
      </header>
      <main>
        <SystemStatus />
      </main>
    </div>
  );
}
