import { useCallback, useEffect, useState } from "react";

/** Tema escolhido pela pessoa; "system" segue o sistema operacional. */
export type Theme = "light" | "dark" | "system";

export const THEME_STORAGE_KEY = "timetrack:theme";

export function readTheme(): Theme {
  try {
    const v = window.localStorage.getItem(THEME_STORAGE_KEY);
    return v === "light" || v === "dark" ? v : "system";
  } catch {
    return "system";
  }
}

/**
 * Aplica o tema no `<html data-theme>`. O index.html faz o mesmo antes do
 * React carregar, para a página não piscar no tema errado.
 */
export function applyTheme(theme: Theme) {
  const root = document.documentElement;
  if (theme === "system") delete root.dataset.theme;
  else root.dataset.theme = theme;
}

const ORDER: Theme[] = ["system", "light", "dark"];

export const THEME_LABEL: Record<Theme, string> = {
  system: "Tema do sistema",
  light: "Tema claro",
  dark: "Tema escuro",
};

/** Tema atual e a função que passa para o próximo (sistema → claro → escuro). */
export function useTheme() {
  const [theme, setTheme] = useState<Theme>(readTheme);
  useEffect(() => {
    applyTheme(theme);
    try {
      if (theme === "system") window.localStorage.removeItem(THEME_STORAGE_KEY);
      else window.localStorage.setItem(THEME_STORAGE_KEY, theme);
    } catch {
      // Sem localStorage (modo privado antigo): o tema vale só nesta aba.
    }
  }, [theme]);
  const cycle = useCallback(() => setTheme((t) => ORDER[(ORDER.indexOf(t) + 1) % ORDER.length]!), []);
  return { theme, setTheme, cycle };
}
