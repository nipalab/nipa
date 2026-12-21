import { screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { External } from "@/api/desktop";
import { renderWithProviders } from "@/test/render";
import { ExternalsNotice } from "./ExternalsNotice";

const ext = (path: string, state: string): External => ({ path, url: "u", pin: "", sparse: [], state });

describe("ExternalsNotice", () => {
  it("renders nothing while every external is fine", () => {
    const { container } = renderWithProviders(<ExternalsNotice externals={[ext("a", "ok"), ext("b", "optional")]} onShow={() => {}} />);
    expect(container).toBeEmptyDOMElement();
    renderWithProviders(<ExternalsNotice />);
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("counts the externals that need a look and links to the tab", async () => {
    const onShow = vi.fn();
    const { unmount } = renderWithProviders(<ExternalsNotice externals={[ext("a", "moved"), ext("b", "missing"), ext("c", "ok")]} onShow={onShow} />);
    expect(screen.getByRole("status")).toHaveTextContent("2 externals need attention");
    await userEvent.click(screen.getByRole("button", { name: /View externals/ }));
    expect(onShow).toHaveBeenCalled();
    unmount();

    renderWithProviders(<ExternalsNotice externals={[ext("a", "moved")]} />);
    expect(screen.getByRole("status")).toHaveTextContent("1 external needs attention");
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
  });
});
