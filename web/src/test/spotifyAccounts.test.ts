import { describe, expect, it } from "vitest";
import type { SpotifyAccount } from "../api/types";
import { spotifyMock } from "../api/mock_spotify";
import {
  accountActions, accountOf, accountState, accountsSummary, assignablePeople, canLinkFor, isOwn, type Viewer,
} from "../lib/spotifyAccounts";

const acc = (a: Partial<SpotifyAccount> & { id: string }): SpotifyAccount => ({
  label: a.id, default: false, token_ok: true, paired: false, running: false, ...a,
});

const def = acc({ id: "def", label: "Общий", default: true });
const tasya = acc({ id: "tasya", label: "Тася", person_id: "p-tasya", device: "Cheshire · Тася" });
const fedya = acc({ id: "fedya", label: "Федя", person_id: "p-fedya", device: "Cheshire · Федя", paired: true });

const admin: Viewer = { isAdmin: true };
const tasyaUser: Viewer = { isAdmin: false, personId: "p-tasya" };
const kid: Viewer = { isAdmin: false, personId: "p-kid" };

describe("account state", () => {
  it("the default plays through the stations; a personal one is paired, waiting for pairing or not connected", () => {
    expect(accountState(def)).toMatchObject({ tone: "ok", text: "играет через станции" });
    expect(accountState(fedya)).toMatchObject({ tone: "ok", text: "колонки подключены" });
    expect(accountState({ ...fedya, running: true, station: "Кухня" }).text).toBe("играет: Кухня");
    expect(accountState(tasya)).toMatchObject({ tone: "warn", text: "колонки не подключены" });
    const now = Date.parse("2026-12-05T12:00:00Z");
    const waiting = { ...tasya, pairing_until: "2026-12-05T12:10:00Z" };
    expect(accountState(waiting, now).text).toBe("ждёт: выберите «Cheshire · Тася» в Spotify");
    expect(accountState(waiting, now + 3_600_000).text).toBe("колонки не подключены");
  });
  it("a token that did not decrypt means relink", () => {
    expect(accountState({ ...def, token_ok: false })).toMatchObject({ tone: "bad", text: "нужна привязка заново" });
  });
});

describe("rights", () => {
  it("a member touches only their own account and assigns neither the default nor people", () => {
    expect(isOwn(tasya, tasyaUser)).toBe(true);
    expect(isOwn(fedya, tasyaUser)).toBe(false);
    expect(isOwn(def, tasyaUser)).toBe(false);
    expect(accountActions(tasya, tasyaUser)).toEqual({ relink: true, pair: true, unlink: true, setDefault: false, assign: false });
    expect(accountActions(fedya, tasyaUser)).toEqual({ relink: false, pair: false, unlink: false, setDefault: false, assign: false });
    // A member does not unlink their own default account.
    expect(accountActions({ ...def, person_id: "p-tasya" }, tasyaUser).unlink).toBe(false);
  });
  it("the admin can do everything; default and pairing only where they make sense", () => {
    expect(accountActions(def, admin)).toEqual({ relink: true, pair: false, unlink: true, setDefault: false, assign: true });
    expect(accountActions(fedya, admin)).toMatchObject({ pair: false, setDefault: true });
    expect(accountActions({ ...tasya, token_ok: false }, admin)).toMatchObject({ pair: false, setDefault: false, relink: true });
  });
  it("linking an account to a person: for oneself or by the admin, and only if they have none yet", () => {
    const all = [def, tasya, fedya];
    expect(canLinkFor("p-kid", all, kid)).toBe(true);
    expect(canLinkFor("p-kid", all, tasyaUser)).toBe(false);
    expect(canLinkFor("p-tasya", all, tasyaUser)).toBe(false);
    expect(canLinkFor("p-kid", all, admin)).toBe(true);
    expect(accountOf(all, "p-fedya")?.id).toBe("fedya");
  });
});

describe("choosing a person and the summary", () => {
  const people = [{ id: "p-tasya", name: "Тася" }, { id: "p-fedya", name: "Федя" }, { id: "p-kid", name: "Кид" }];
  it("a person with an account is not offered to another account but stays with their own", () => {
    expect(assignablePeople(people, [def, tasya, fedya]).map((p) => p.id)).toEqual(["p-kid"]);
    expect(assignablePeople(people, [def, tasya, fedya], "p-tasya").map((p) => p.id)).toEqual(["p-tasya", "p-kid"]);
  });
  it("summary", () => {
    expect(accountsSummary([])).toBe("аккаунтов нет");
    expect(accountsSummary([def, tasya])).toBe("2 аккаунта, по умолчанию — Общий");
  });
});

describe("accounts mock", () => {
  it("the default moves; an unlinked default hands over the mark", () => {
    const list = () => (spotifyMock("GET", "/ui/api/spotify/accounts", {})![0] as { accounts: SpotifyAccount[] }).accounts;
    expect(list().filter((a) => a.default)).toHaveLength(1);
    expect(spotifyMock("POST", "/ui/api/spotify/accounts/pair", { id: "legacy" })![1]).toBe(409);
    expect(spotifyMock("POST", "/ui/api/spotify/accounts/save", { id: "a1b2c3", default: true })![1]).toBe(200);
    expect(list().find((a) => a.default)?.id).toBe("a1b2c3");
    spotifyMock("POST", "/ui/api/spotify/accounts/delete", { id: "a1b2c3" });
    expect(list().map((a) => [a.id, a.default])).toEqual([["legacy", true]]);
    expect(spotifyMock("GET", "/ui/api/overview", {})).toBeUndefined();
  });
});
