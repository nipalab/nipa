import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { Toast } from "./Toast";

afterEach(() => vi.useRealTimers());

describe("Toast", () => {
  it("dismisses success messages on its own", () => {
    vi.useFakeTimers();
    const onDismiss = vi.fn();
    render(<Toast message="Pushed" tone="success" onDismiss={onDismiss} />);
    expect(screen.getByRole("status")).toHaveTextContent("Pushed");
    act(() => vi.advanceTimersByTime(4000));
    expect(onDismiss).toHaveBeenCalledOnce();
  });

  it("keeps errors until dismissed", () => {
    vi.useFakeTimers();
    const onDismiss = vi.fn();
    render(<Toast message="Failed" onDismiss={onDismiss} />);
    expect(screen.getByRole("alert")).toHaveTextContent("Failed");
    act(() => vi.advanceTimersByTime(10000));
    expect(onDismiss).not.toHaveBeenCalled();
  });

  it("keeps warnings until dismissed, without announcing an error", () => {
    vi.useFakeTimers();
    const onDismiss = vi.fn();
    const { container, rerender } = render(<Toast message="Pushed" tone="success" onDismiss={onDismiss} />);
    expect(container.querySelector(".bg-success")).toBeInTheDocument();
    rerender(<Toast message="Pushed, with a note" tone="warning" onDismiss={onDismiss} />);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("Pushed, with a note");
    expect(container.querySelector(".bg-warning")).toBeInTheDocument();
    act(() => vi.advanceTimersByTime(10000));
    expect(onDismiss).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
    expect(onDismiss).toHaveBeenCalledOnce();
  });

  it("offers an action for longer and closes when it runs", () => {
    vi.useFakeTimers();
    const onDismiss = vi.fn();
    const run = vi.fn();
    render(<Toast message="Discarded" tone="success" action={{ label: "Undo", run }} onDismiss={onDismiss} />);
    act(() => vi.advanceTimersByTime(9000));
    expect(onDismiss).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Undo" }));
    expect(run).toHaveBeenCalledOnce();
    expect(onDismiss).toHaveBeenCalledOnce();
  });
});
