import type { SpotifyAccount } from "./types";

// Mock of the Spotify accounts (`VITE_MOCK=1 npm run dev`): the shared default account and Glasha's account,
// whose personal device is not connected yet. Linking leads to the hub's result page; in the mock it is
// #/integrations/spotify instead, and «Подключить колонки» counts as paired after 5 s.

const now = () => new Date().toISOString();

const accounts: SpotifyAccount[] = [
  { id: "legacy", label: "Дом", display_name: "Дом", spotify_user_id: "owner", default: true, token_ok: true, paired: true, running: false,
    updated_at: new Date(Date.now() - 86_400_000 * 20).toISOString() },
  { id: "a1b2c3", label: "Glasha", display_name: "Glasha", spotify_user_id: "glasha", person_id: "9f2c11ab", person_name: "Глаша",
    default: false, token_ok: true, device: "Cheshire · Glasha", paired: false, running: false, updated_at: now() },
];

const ok = { ok: true };

/** The mock's answer to an accounts request, or undefined if it is not its path. */
export function spotifyMock(method: string, path: string, body: Record<string, unknown>): [unknown, number] | undefined {
  if (!path.startsWith("/ui/api/spotify/")) return undefined;
  const find = () => accounts.find((a) => a.id === body.id);
  switch (`${method} ${path}`) {
    case "GET /ui/api/spotify/accounts":
      return [{ configured: true, can_manage: true, accounts }, 200];
    case "POST /ui/api/spotify/link":
      return [{ url: "#/integrations/spotify" }, 200];
    case "POST /ui/api/spotify/accounts/save": {
      const a = find();
      if (!a) return [{ error: "нет такого аккаунта Spotify" }, 404];
      if (typeof body.person_id === "string") {
        a.person_id = body.person_id || undefined;
        a.person_name = body.person_id ? "Человек" : undefined;
      }
      if (body.default === true) {
        for (const x of accounts) x.default = x === a;
        a.device = undefined;
      }
      return [ok, 200];
    }
    case "POST /ui/api/spotify/accounts/delete": {
      const i = accounts.findIndex((a) => a.id === body.id);
      if (i < 0) return [{ error: "нет такого аккаунта Spotify" }, 404];
      const [gone] = accounts.splice(i, 1);
      if (gone?.default && accounts[0]) accounts[0].default = true;
      return [ok, 200];
    }
    case "POST /ui/api/spotify/accounts/pair": {
      const a = find();
      if (!a) return [{ error: "нет такого аккаунта Spotify" }, 404];
      if (a.default) return [{ error: "аккаунт по умолчанию играет через устройства станций" }, 409];
      const until = new Date(Date.now() + 15 * 60_000).toISOString();
      Object.assign(a, { running: true, pairing_until: until });
      setTimeout(() => Object.assign(a, { paired: true, pairing_until: undefined }), 5000);
      return [{ device: a.device, until }, 200];
    }
  }
  return [{ error: "not found" }, 404];
}
