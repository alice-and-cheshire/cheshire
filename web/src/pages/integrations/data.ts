import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useMemo } from "react";
import { api } from "../../api/client";
import { mcpApi, type McpServers } from "../../api/mcp";
import type { SettingKey, SettingsSaveBody } from "../../api/types";
import { useToast } from "../../components/toast";
import { usePoll } from "../../lib/hooks";
import { savedMessage } from "../../lib/settingsForm";

// Data of the Integrations pages: the MCP registry (polled: the server state changes by itself), the
// Home Assistant and Spotify keys (once and after saving) and saving those keys.

export const MCP_INTERVAL_MS = 5000;

const MCP_KEY = ["mcp", "servers"];

/** The MCP registry; a POST answer (save, switch) replaces the polled one at once. */
export function useMcpServers() {
  const poll = usePoll(MCP_KEY, (s) => mcpApi.servers(s), MCP_INTERVAL_MS);
  const qc = useQueryClient();
  const update = useCallback(async (v: McpServers) => {
    // A poll started before the POST would bring back the old state: cancel it, put in the POST answer and
    // ask again.
    await qc.cancelQueries({ queryKey: MCP_KEY });
    qc.setQueryData(MCP_KEY, v);
    await qc.invalidateQueries({ queryKey: MCP_KEY });
  }, [qc]);
  return { ...poll, update };
}

/** What the hub applies without a restart (the applied of the save answer). */
const LIVE: Record<string, string> = { "home-assistant": "MCP-сервер Home Assistant переподключён" };

/** Integration keys by group (homeassistant, music) and saving them. */
export function useIntegrationSettings() {
  const poll = usePoll(["integrations", "settings"], (s) => api.integrationSettings(s), 0);
  const toast = useToast();
  const { refresh } = poll;
  const keys = poll.data?.keys;
  const pick = useCallback((names: string[]) => names.map((n) => keys?.find((k) => k.name === n)).filter((k): k is SettingKey => Boolean(k)), [keys]);
  const save = useCallback(async (body: SettingsSaveBody) => {
    const r = await api.integrationSettingsSave(body);
    // The address changed: the stored secret does not move to it, it has to be entered again.
    if (r.cleared?.length) toast(`Адрес сменился, секреты стёрты: ${r.cleared.join(", ")} — введите заново`, "error");
    if (r.apply_error) toast(`Сразу применить не удалось: ${r.apply_error}`, "error");
    refresh();
    return savedMessage(r, LIVE);
  }, [refresh, toast]);
  return { ...poll, keys, pick, save, restart: Boolean(poll.data?.restart_required) };
}

/** The section's key set: the same array until the keys are re-read (the form is not reset). */
export function useKeys(pick: (names: string[]) => SettingKey[], names: string[]): SettingKey[] {
  // Callers pass a new array on every render: the dependency is its content.
  const list = names.join(",");
  return useMemo(() => pick(list ? list.split(",") : []), [pick, list]);
}
