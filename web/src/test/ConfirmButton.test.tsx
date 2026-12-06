// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { ConfirmButton, ConfirmPrompt } from "../components/ConfirmButton";

afterEach(cleanup);

describe("ConfirmButton", () => {
  it("asks, acts and becomes a button again", async () => {
    let done = 0;
    let finish!: () => void;
    render(<ConfirmButton confirm="Удалить насовсем" onConfirm={() => new Promise<void>((r) => { done++; finish = r; })}>Удалить</ConfirmButton>);
    fireEvent.click(screen.getByRole("button", { name: "Удалить" }));
    expect(screen.getByRole("button", { name: "Отмена" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Удалить насовсем" }));
    expect(done).toBe(1);
    expect(screen.getByRole("button", { name: "Удалить насовсем" })).toBeTruthy(); // while it runs
    await act(async () => finish());
    expect(screen.getByRole("button", { name: "Удалить" })).toBeTruthy();
  });
  it("Отмена does nothing", () => {
    let done = 0;
    render(<ConfirmButton confirm="Отозвать" tone="primary" onConfirm={() => done++}>Отозвать токен</ConfirmButton>);
    const trigger = screen.getByRole("button", { name: "Отозвать токен" });
    expect(trigger.className).toBe("button small primary");
    fireEvent.click(trigger);
    fireEvent.click(screen.getByRole("button", { name: "Отмена" }));
    expect(done).toBe(0);
    expect(screen.getByRole("button", { name: "Отозвать токен" })).toBeTruthy();
  });
  it("prompt: a busy button is disabled, page size", () => {
    render(<ConfirmPrompt confirm="Убрать" busy small={false} onConfirm={() => {}} onCancel={() => {}} />);
    const b = screen.getByRole("button", { name: "Убрать" }) as HTMLButtonElement;
    expect(b.disabled).toBe(true);
    expect(b.className).toBe("button danger");
  });
});
