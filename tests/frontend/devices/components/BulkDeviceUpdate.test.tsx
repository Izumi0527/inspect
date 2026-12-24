import React from "react";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";

import { BulkDeviceUpdate } from "@/features/devices/components/BulkDeviceUpdate";

jest.mock("@/components/ui/select", () => {
  const React = require("react") as typeof import("react");

  const SelectTrigger = ({ children }: { children?: React.ReactNode }) => <>{children}</>;
  SelectTrigger.displayName = "MockSelectTrigger";

  const SelectContent = ({ children }: { children?: React.ReactNode }) => <>{children}</>;
  SelectContent.displayName = "MockSelectContent";

  const SelectItem = ({ children }: { children?: React.ReactNode }) => <>{children}</>;
  SelectItem.displayName = "MockSelectItem";

  const SelectValue = ({ placeholder }: { placeholder?: string }) => <>{placeholder ?? null}</>;
  SelectValue.displayName = "MockSelectValue";

  const extractItems = (node: React.ReactNode): React.ReactElement[] =>
    React.Children.toArray(node)
      .filter((child): child is React.ReactElement => React.isValidElement(child))
      .flatMap((child) => {
        if ((child.type as { displayName?: string }).displayName === "MockSelectItem") {
          return [child];
        }
        if (child.props?.children) {
          return extractItems(child.props.children);
        }
        return [];
      });

  return {
    Select: ({
      value,
      onValueChange,
      children,
    }: {
      value?: string;
      onValueChange?: (value: string) => void;
      children: React.ReactNode;
    }) => {
      const childArray = React.Children.toArray(children).filter(React.isValidElement);
      const trigger = childArray.find(
        (child) =>
          (child.type as { displayName?: string }).displayName === "MockSelectTrigger",
      ) as React.ReactElement | undefined;
      const items = extractItems(children);

      return (
        <select
          value={value}
          aria-label={trigger?.props?.["aria-label"]}
          onChange={(event) => onValueChange?.(event.target.value)}
        >
          <option value="">请选择</option>
          {items.map((item) => (
            <option key={item.props.value} value={item.props.value}>
              {item.props.children}
            </option>
          ))}
        </select>
      );
    },
    SelectTrigger,
    SelectContent,
    SelectItem,
    SelectValue,
  };
});

const selectedDevices = [
  {
    id: 1,
    name: "edge-01",
    ip: "10.0.0.1",
    device_type: "router" as const,
    status: "online" as const,
    location: "机房A",
    last_seen: "",
    uptime: "",
    alert_count: 1,
  },
];

describe("BulkDeviceUpdate", () => {
  it("打开时应使用真正的对话框语义渲染，而不是直接铺进页面", () => {
    render(
      <BulkDeviceUpdate
        isOpen
        onClose={jest.fn()}
        selectedDevices={selectedDevices}
        onBulkUpdate={jest.fn().mockResolvedValue(undefined)}
        isProcessing={false}
      />,
    );

    expect(
      screen.getByRole("dialog", { name: "批量更新设备" }),
    ).toBeInTheDocument();
    expect(screen.getByText("edge-01")).toBeInTheDocument();
  });

  it("选择拓扑角色为「自动识别」(auto) 时应显式提交 topology_role: ''", async () => {
    const onBulkUpdate = jest.fn().mockResolvedValue(undefined);
    render(
      <BulkDeviceUpdate
        isOpen
        onClose={jest.fn()}
        selectedDevices={selectedDevices}
        onBulkUpdate={onBulkUpdate}
        isProcessing={false}
      />,
    );

    fireEvent.click(screen.getByLabelText("拓扑角色"));
    const roleSelect = screen.getByRole("combobox", { name: "拓扑角色更新值" });
    fireEvent.change(roleSelect, { target: { value: "auto" } });

    expect(screen.getByText("• 拓扑角色: 自动识别")).toBeInTheDocument();

    const submitBtn = screen.getByRole("button", { name: "批量更新" });
    expect(submitBtn).toBeEnabled();
    fireEvent.click(submitBtn);

    await waitFor(() => {
      expect(onBulkUpdate).toHaveBeenCalledWith({ topology_role: "" });
    });
  });

  it("选择拓扑角色为「核心」(core) 时应提交 topology_role: 'core'", async () => {
    const onBulkUpdate = jest.fn().mockResolvedValue(undefined);
    render(
      <BulkDeviceUpdate
        isOpen
        onClose={jest.fn()}
        selectedDevices={selectedDevices}
        onBulkUpdate={onBulkUpdate}
        isProcessing={false}
      />,
    );

    fireEvent.click(screen.getByLabelText("拓扑角色"));
    const roleSelect = screen.getByRole("combobox", { name: "拓扑角色更新值" });
    fireEvent.change(roleSelect, { target: { value: "core" } });

    expect(screen.getByText("• 拓扑角色: 核心")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "批量更新" }));

    await waitFor(() => {
      expect(onBulkUpdate).toHaveBeenCalledWith({ topology_role: "core" });
    });
  });
});
