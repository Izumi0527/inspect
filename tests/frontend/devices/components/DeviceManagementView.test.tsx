import React from "react";
import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from "@testing-library/react";
import { DeviceManagementView } from "@/features/devices/components/DeviceManagementView";
import { fetchDeviceStats } from "@/features/devices/api/devices.api";

const mockLoadDevices = jest.fn(() => Promise.resolve());
const mockSetError = jest.fn();
const mockAddDevice = jest.fn();
const mockRemoveDevice = jest.fn();
const mockImportDevices = jest.fn();
const mockInvalidateQueries = jest.fn();

const createMockDevice = (id: number, overrides: Partial<{
  name: string;
  ip: string;
  device_type: "router" | "switch";
  topology_role?: "core" | "aggregation" | "access" | "router" | "firewall" | "edge" | "";
  topology_role_manual?: boolean;
  status: "online" | "offline";
  location: string;
  last_seen: string;
  uptime: string;
  alert_count: number;
}> = {}) => ({
  id,
  name: overrides.name ?? `edge-0${id}`,
  ip: overrides.ip ?? `10.0.0.${id}`,
  device_type: overrides.device_type ?? ("router" as const),
  topology_role: overrides.topology_role,
  topology_role_manual: overrides.topology_role_manual,
  status: overrides.status ?? ("online" as const),
  location: overrides.location ?? "A区",
  last_seen: overrides.last_seen ?? "2026-03-10T00:00:00Z",
  uptime: overrides.uptime ?? "3600",
  alert_count: overrides.alert_count ?? 1,
});

let mockDevices = [
  {
    ...createMockDevice(1),
  },
];
let mockError: string | null = null;
let mockSearchParams = new URLSearchParams();

jest.mock("next/navigation", () => ({
  useSearchParams: () => mockSearchParams,
  useRouter: () => ({
    push: jest.fn(),
    replace: jest.fn(),
    prefetch: jest.fn(),
    back: jest.fn(),
    forward: jest.fn(),
    refresh: jest.fn(),
  }),
  usePathname: () => "/devices",
}));

jest.mock("framer-motion", () => ({
  motion: {
    div: ({ children, ...props }: React.HTMLAttributes<HTMLDivElement>) => (
      <div {...props}>{children}</div>
    ),
  },
  AnimatePresence: ({ children }: React.PropsWithChildren) => <>{children}</>,
}));

jest.mock("@/lib/contexts/auth-context", () => ({
  useAuth: () => ({
    user: {
      permissions: ["devices:create", "devices:update", "devices:delete"],
    },
  }),
}));

jest.mock("react-hot-toast", () => ({
  __esModule: true,
  default: {
    success: jest.fn(),
    error: jest.fn(),
  },
}));

jest.mock("@/components/layout", () => ({
  AppLayout: ({
    children,
    title,
    alertCount,
  }: {
    children: React.ReactNode;
    title?: string;
    alertCount?: number;
  }) => (
    <div data-testid="app-layout" data-alert-count={alertCount ?? 0}>
      <h1>{title}</h1>
      {children}
    </div>
  ),
}));

jest.mock("@/components/atoms", () => ({
  Card: ({ children }: { children: React.ReactNode }) => <div>{children}</div>,
  CardHeader: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  CardTitle: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  CardContent: ({ children }: { children: React.ReactNode }) => (
    <div>{children}</div>
  ),
  Button: ({
    children,
    onClick,
    disabled,
    "aria-label": ariaLabel,
  }: {
    children: React.ReactNode;
    onClick?: () => void;
    disabled?: boolean;
    "aria-label"?: string;
  }) => (
    <button type="button" onClick={onClick} disabled={disabled} aria-label={ariaLabel}>
      {children}
    </button>
  ),
  Badge: ({ children }: { children: React.ReactNode }) => (
    <span>{children}</span>
  ),
  Input: ({
    value,
    onChange,
    placeholder,
  }: {
    value?: string;
    onChange?: React.ChangeEventHandler<HTMLInputElement>;
    placeholder?: string;
    className?: string;
  }) => (
    <input value={value} onChange={onChange} placeholder={placeholder} />
  ),
  ConfirmModal: ({
    isOpen,
    title,
    description,
    onClose,
    onConfirm,
    confirmText,
    cancelText,
  }: {
    isOpen: boolean;
    title: string;
    description: string;
    onClose: () => void;
    onConfirm: () => void | Promise<void>;
    confirmText?: string;
    cancelText?: string;
  }) =>
    isOpen ? (
      <div>
        <div>{title}</div>
        <div>{description}</div>
        <button type="button" onClick={() => onClose()}>
          {cancelText ?? "取消"}
        </button>
        <button
          type="button"
          onClick={async () => {
            await onConfirm();
          }}
        >
          {confirmText ?? "确认"}
        </button>
      </div>
    ) : null,
  Table: ({
    data,
    columns,
    rowSelection,
    pagination,
  }: {
    data: Array<{ id: number; name: string }>;
    columns?: Array<{
      key: string;
      render?: (value: unknown, record: { id: number; name: string }) => React.ReactNode;
    }>;
    rowSelection?: {
      selectedRowKeys: Array<string | number>;
      onChange: (
        selectedRowKeys: Array<string | number>,
        selectedRows: Array<{ id: number; name: string }>,
      ) => void;
    };
    pagination?: {
      current: number;
      pageSize: number;
      total: number;
      onChange: (page: number, pageSize: number) => void;
    };
  }) => (
    <div>
      <button
        type="button"
        onClick={() => {
          const nextKeys = Array.from(
            new Set([...(rowSelection?.selectedRowKeys ?? []), data[0]?.id].filter(Boolean)),
          );
          rowSelection?.onChange(nextKeys, [data[0]]);
        }}
      >
        选择第一行
      </button>
      <button
        type="button"
        onClick={() => {
          const nextKeys = (rowSelection?.selectedRowKeys ?? []).filter(
            (k) => k !== data[0]?.id,
          );
          rowSelection?.onChange(nextKeys, []);
        }}
      >
        取消选择第一行
      </button>
      <button
        type="button"
        onClick={() =>
          pagination?.onChange((pagination?.current ?? 1) + 1, pagination.pageSize)
        }
      >
        下一页
      </button>
      {data.map((item) => (
        <div key={item.id}>
          <span>{item.name}</span>
          {columns?.find((column) => column.key === "topology_role")?.render?.(undefined, item)}
        </div>
      ))}
      {/* 仅渲染首行操作列，供单台删除等行内操作用例驱动 */}
      {data[0] && columns?.find((column) => column.key === "actions")?.render?.(undefined, data[0])}
    </div>
  ),
}));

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
          className={trigger?.props?.className}
          onChange={(event) => onValueChange?.(event.target.value)}
        >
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

jest.mock("@/features/devices/components/DeviceIcon", () => ({
  DeviceIcon: () => <div>icon</div>,
  StatusBadge: ({ status }: { status: string }) => <span>{status}</span>,
  getDeviceTypeLabel: (value: string) => value,
}));

jest.mock("@/features/devices/components/DeviceProbeButton", () => ({
  DeviceProbeButton: () => <button type="button">探测</button>,
}));

jest.mock("@/features/devices/components/BulkDeviceImport", () => ({
  BulkDeviceImport: () => null,
}));

jest.mock("@/features/devices/components/BulkDeviceUpdate", () => ({
  BulkDeviceUpdate: ({
    isOpen,
    selectedDevices,
    onBulkUpdate,
  }: {
    isOpen: boolean;
    selectedDevices: Array<{ id: number; name: string }>;
    onBulkUpdate: (updates: Record<string, unknown>) => Promise<void>;
  }) =>
    isOpen ? (
      <div>
        <div>批量更新设备弹窗</div>
        {selectedDevices.map((device) => (
          <div key={device.id}>{device.name}</div>
        ))}
        <button
          type="button"
          onClick={() => onBulkUpdate({ location: "机房-Z" })}
        >
          提交批量更新
        </button>
      </div>
    ) : null,
}));

jest.mock("@/features/devices/components/modals/AddDeviceModal", () => ({
  AddDeviceModal: () => null,
}));

jest.mock("@/features/devices/components/modals/DeviceDetailsModal", () => ({
  DeviceDetailsModal: () => null,
}));

jest.mock("@/features/devices/components/modals/EditDeviceModal", () => ({
  EditDeviceModal: () => null,
}));

jest.mock("@tanstack/react-query", () => ({
  ...jest.requireActual("@tanstack/react-query"),
  useQueryClient: () => ({ invalidateQueries: mockInvalidateQueries }),
}));

jest.mock("@/features/devices/hooks/useDevices", () => {
  const React = require("react");

  return {
    useDevices: () => ({
      devices: mockDevices,
      total: mockDevices.length,
      loading: false,
      error: mockError,
      setError: mockSetError,
      addDevice: mockAddDevice,
      removeDevice: mockRemoveDevice,
      importDevices: mockImportDevices,
      loadDevices: mockLoadDevices,
    }),
    useDeviceFilters: () => {
      const [filters, setFilters] = React.useState({
        searchQuery: "",
        statusFilter: "all",
        typeFilter: "all",
      });

      return {
        filters,
        updateFilter: (key: string, value: string) =>
          setFilters((prev: Record<string, string>) => ({
            ...prev,
            [key]: value,
          })),
      };
    },
  };
});

jest.mock("@/features/devices/api/devices.api", () => ({
  fetchDevice: jest.fn(),
  fetchDeviceStats: jest.fn(),
  updateDevice: jest.fn(),
  batchDeleteDevices: jest.fn(),
  fetchDeviceInspectionCount: jest.fn(),
  batchProbeDevices: jest.fn(),
  bulkUpdateDevices: jest.fn(),
  fetchAllFilteredDevices: jest.fn(),
}));

describe("DeviceManagementView", () => {
  beforeEach(() => {
    jest.clearAllMocks();
    mockLoadDevices.mockResolvedValue(undefined);
    mockDevices = [createMockDevice(1)];
    mockError = null;
    mockSearchParams = new URLSearchParams();
    (fetchDeviceStats as jest.Mock).mockResolvedValue({
      total_devices: 1,
      online_devices: 1,
      offline_devices: 0,
      alerting_devices: 1,
      total_alerts: 2,
    });
  });

  afterEach(() => {
    jest.useRealTimers();
  });

  it("应随轮询周期刷新顶栏告警统计数据", async () => {
    jest.useFakeTimers();

    render(<DeviceManagementView />);

    await waitFor(() => {
      expect(fetchDeviceStats).toHaveBeenCalledTimes(1);
    });

    await act(async () => {
      jest.advanceTimersByTime(60000);
      await Promise.resolve();
    });

    expect(fetchDeviceStats).toHaveBeenCalledTimes(2);
  });

  it("不再渲染顶部 5 张统计卡片，但仍保留 fetchDeviceStats 供顶栏告警角标使用", async () => {
    render(<DeviceManagementView />);

    await waitFor(() => {
      expect(fetchDeviceStats).toHaveBeenCalled();
      expect(screen.getByTestId("app-layout")).toHaveAttribute("data-alert-count", "2");
    });

    expect(screen.queryByText("总设备数")).not.toBeInTheDocument();
    expect(screen.queryByText("在线设备")).not.toBeInTheDocument();
    expect(screen.queryByText("离线设备")).not.toBeInTheDocument();
    expect(screen.queryByText("告警设备")).not.toBeInTheDocument();
    expect(screen.queryByText("总告警数")).not.toBeInTheDocument();
  });

  it("下载模板 CSV 应只包含一行注明模板的数据", async () => {
    let capturedBlob: Blob | null = null;
    const originalCreateObjectURL = URL.createObjectURL;
    const createdAnchors: HTMLAnchorElement[] = [];
    const originalCreateElement = document.createElement.bind(document);

    Object.defineProperty(URL, "createObjectURL", {
      configurable: true,
      value: jest.fn((blob: Blob) => {
        capturedBlob = blob;
        return "blob:device-template";
      }),
    });

    const createElementSpy = jest
      .spyOn(document, "createElement")
      .mockImplementation(((tagName: string, options?: ElementCreationOptions) => {
        const element = originalCreateElement(tagName, options);
        if (tagName.toLowerCase() === "a") {
          createdAnchors.push(element as HTMLAnchorElement);
        }
        return element;
      }) as typeof document.createElement);
    const clickSpy = jest
      .spyOn(HTMLAnchorElement.prototype, "click")
      .mockImplementation(() => undefined);

    try {
      render(<DeviceManagementView />);

      await waitFor(() => {
        expect(mockLoadDevices).toHaveBeenCalled();
        expect(fetchDeviceStats).toHaveBeenCalled();
      });
      await act(async () => {
        await Promise.resolve();
      });

      fireEvent.click(screen.getByRole("button", { name: "下载模板" }));

      expect(capturedBlob).not.toBeNull();
      expect(createdAnchors[0].download).toBe("设备导入模板.csv");
      expect(createdAnchors[0].href).toBe("blob:device-template");
      expect(clickSpy).toHaveBeenCalledTimes(1);

      const csvText = (
        await new Promise<string>((resolve, reject) => {
          const reader = new FileReader();
          reader.onload = () => resolve(String(reader.result ?? ""));
          reader.onerror = () => reject(reader.error);
          reader.readAsText(capturedBlob!);
        })
      ).replace(/^\uFEFF/, "");
      const rows = csvText.split("\r\n");

      expect(rows).toHaveLength(2);
      expect(rows[0]).toBe(
        "设备名称,IP地址,设备类型,厂商,拓扑角色,位置,描述,SNMP版本,SNMP端口,SNMP团体字符串,CLI协议,SSH用户名,SSH密码,SSH端口,Telnet用户名,Telnet密码,Telnet端口,Enable密码",
      );
      // 示例行列数必须与表头一致，否则 Excel 打开后列会错位
      expect(rows[1].split(",")).toHaveLength(rows[0].split(",").length);
      expect(rows[1]).toContain("模板");
      expect(rows[1]).not.toContain("核心交换机1");
      expect(rows[1]).not.toContain("路由器网关1");
      expect(rows[1]).not.toContain("边界防火墙1");
    } finally {
      createElementSpy.mockRestore();
      clickSpy.mockRestore();

      if (originalCreateObjectURL) {
        Object.defineProperty(URL, "createObjectURL", {
          configurable: true,
          value: originalCreateObjectURL,
        });
      } else {
        Reflect.deleteProperty(URL, "createObjectURL");
      }
    }
  });

  it("筛选变化后应清空跨页批量选择，避免旧筛选结果残留", async () => {
    render(<DeviceManagementView />);

    fireEvent.click(screen.getByRole("button", { name: "选择第一行" }));

    expect(screen.getByRole("region", { name: "批量操作栏" })).toBeInTheDocument();
    expect(screen.getByText("已选择 1 项")).toBeInTheDocument();

    fireEvent.change(screen.getByRole("combobox", { name: "设备状态筛选" }), {
      target: { value: "online" },
    });

    await waitFor(() => {
      expect(screen.queryByRole("region", { name: "批量操作栏" })).not.toBeInTheDocument();
      expect(screen.queryByText("已选择 1 项")).not.toBeInTheDocument();
    });
  });

  it("筛选变化时应直接请求第一页，避免先请求旧页码再回跳", async () => {
    render(<DeviceManagementView />);

    await waitFor(() => {
      expect(mockLoadDevices).toHaveBeenCalledTimes(1);
    });

    fireEvent.click(screen.getByRole("button", { name: "下一页" }));

    await waitFor(() => {
      expect(mockLoadDevices).toHaveBeenCalledTimes(2);
    });

    fireEvent.change(screen.getByRole("combobox", { name: "设备状态筛选" }), {
      target: { value: "online" },
    });

    await waitFor(() => {
      expect(mockLoadDevices).toHaveBeenCalledTimes(3);
    });

    expect(mockLoadDevices).toHaveBeenLastCalledWith(
      expect.objectContaining({
        page: 1,
        page_size: 10,
        status: "online",
      }),
    );
  });

  it("跨页选择后打开批量更新时应保留各页设备快照", async () => {
    const { rerender } = render(<DeviceManagementView />);

    fireEvent.click(screen.getByRole("button", { name: "选择第一行" }));

    expect(screen.getByRole("region", { name: "批量操作栏" })).toBeInTheDocument();
    expect(screen.getByText("已选择 1 项")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "下一页" }));

    mockDevices = [createMockDevice(2, { name: "edge-02", status: "offline" })];
    rerender(<DeviceManagementView />);

    await waitFor(() => {
      expect(screen.getByText("已选择 1 项")).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole("button", { name: "选择第一行" }));

    expect(screen.getByText("已选择 2 项")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "批量更新" }));

    await waitFor(() => {
      expect(screen.getByText("批量更新设备弹窗")).toBeInTheDocument();
    });

    const bulkUpdateModal = screen.getByText("批量更新设备弹窗").parentElement;

    expect(bulkUpdateModal).not.toBeNull();
    expect(
      within(bulkUpdateModal as HTMLElement).getByText("edge-01"),
    ).toBeInTheDocument();
    expect(
      within(bulkUpdateModal as HTMLElement).getByText("edge-02"),
    ).toBeInTheDocument();
  });

  it("有数据时发生错误应展示提示条，点击重试应清空错误并重新触发加载", async () => {
    mockError = "boom";

    render(<DeviceManagementView />);

    await waitFor(() => {
      expect(screen.getByText("发生错误：boom")).toBeInTheDocument();
    });

    mockSetError.mockClear();
    mockLoadDevices.mockClear();

    fireEvent.click(screen.getByRole("button", { name: "重试" }));

    expect(mockSetError).toHaveBeenCalledWith(null);
    await waitFor(() => {
      expect(mockLoadDevices).toHaveBeenCalled();
    });
  });

  it("批量删除确认框应提示所选设备的巡检记录会保留设备信息", async () => {
    const { fetchDeviceInspectionCount } = await import("@/features/devices/api/devices.api");
    (fetchDeviceInspectionCount as jest.Mock).mockResolvedValue(12);

    render(<DeviceManagementView />);

    fireEvent.click(screen.getByRole("button", { name: "选择第一行" }));
    const bar = screen.getByRole("region", { name: "批量操作栏" });
    fireEvent.click(within(bar).getByRole("button", { name: "删除" }));

    expect(
      await screen.findByText(/该设备有 12 条巡检记录，删除后这些记录和巡检报告仍会保留/)
    ).toBeInTheDocument();
    expect(fetchDeviceInspectionCount).toHaveBeenCalledWith([1]);
  });

  it("批量删除确认后应调用后端接口，并提示成功", async () => {
    const toast = (await import("react-hot-toast")).default as unknown as {
      success: jest.Mock;
      error: jest.Mock;
    };
    const { batchDeleteDevices } = await import("@/features/devices/api/devices.api");

    (batchDeleteDevices as jest.Mock).mockResolvedValue({
      success: true,
      message: "已删除",
      deleted_count: 1,
      failed_count: 0,
      failed_items: [],
    });

    render(<DeviceManagementView />);

    fireEvent.click(screen.getByRole("button", { name: "选择第一行" }));
    const bar = screen.getByRole("region", { name: "批量操作栏" });
    expect(bar).toBeInTheDocument();
    expect(screen.getByText("已选择 1 项")).toBeInTheDocument();

    fireEvent.click(within(bar).getByRole("button", { name: "删除" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "确认删除" })).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: "确认删除" }));

    await waitFor(() => {
      expect(batchDeleteDevices).toHaveBeenCalledWith([1]);
    });
    expect(toast.success).toHaveBeenCalledWith("已删除");
    // 后端已把被删设备从巡检策略里摘掉；策略列表缓存 5 分钟，不失效会继续显示「设备-N」
    await waitFor(() => {
      expect(mockInvalidateQueries).toHaveBeenCalledWith({ queryKey: ["inspection", "strategies"] });
    });
  });

  it("单台删除成功后应使巡检策略缓存失效", async () => {
    mockRemoveDevice.mockResolvedValue(undefined);

    render(<DeviceManagementView />);

    fireEvent.click(screen.getByRole("button", { name: "删除设备 edge-01" }));
    fireEvent.click(screen.getByRole("button", { name: "删除" }));

    await waitFor(() => {
      expect(mockRemoveDevice).toHaveBeenCalledWith(1);
    });
    await waitFor(() => {
      expect(mockInvalidateQueries).toHaveBeenCalledWith({ queryKey: ["inspection", "strategies"] });
    });
  });

  it("批量更新提交后应调用后端接口并刷新", async () => {
    const toast = (await import("react-hot-toast")).default as unknown as {
      success: jest.Mock;
      error: jest.Mock;
    };
    const { bulkUpdateDevices } = await import("@/features/devices/api/devices.api");

    (bulkUpdateDevices as jest.Mock).mockResolvedValue({
      success: true,
      processed_count: 1,
      failed_count: 0,
      errors: [],
      message: "已更新",
    });

    render(<DeviceManagementView />);

    fireEvent.click(screen.getByRole("button", { name: "选择第一行" }));
    fireEvent.click(screen.getByRole("button", { name: "批量更新" }));
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "提交批量更新" })).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: "提交批量更新" }));

    await waitFor(() => {
      expect(bulkUpdateDevices).toHaveBeenCalledWith({
        device_ids: [1],
        updates: { location: "机房-Z" },
      });
    });
    expect(toast.success).toHaveBeenCalledWith(
      expect.stringContaining("已更新"),
      expect.objectContaining({ duration: expect.any(Number) }),
    );
    expect(toast.success).toHaveBeenCalledWith(
      expect.stringContaining("成功：1 台"),
      expect.objectContaining({ duration: expect.any(Number) }),
    );
  });

  it("从 URL search 参数初始化搜索词后，应在防抖后触发后端请求", async () => {
    jest.useFakeTimers();
    mockSearchParams = new URLSearchParams("search=edge");

    render(<DeviceManagementView />);

    // 先让初次请求完成（不关心参数）
    await waitFor(() => {
      expect(mockLoadDevices).toHaveBeenCalled();
    });

    // 搜索词写入筛选后，防抖 350ms 才会触发真正请求
    await act(async () => {
      jest.advanceTimersByTime(350);
      await Promise.resolve();
    });

    await waitFor(() => {
      expect(mockLoadDevices).toHaveBeenLastCalledWith(
        expect.objectContaining({
          search: "edge",
        }),
      );
    });
  });

  it("筛选下拉应具备明确的可访问名称", async () => {
    render(<DeviceManagementView />);

    await waitFor(() => {
      expect(mockLoadDevices).toHaveBeenCalled();
    });

    expect(
      screen.getByRole("combobox", { name: "设备状态筛选" }),
    ).toBeInTheDocument();
    expect(
      screen.getByRole("combobox", { name: "设备类型筛选" }),
    ).toBeInTheDocument();
  });

  it("全选筛选结果后批量删除应通过 fetchAllFilteredDevices 解析设备 ID 并排除取消勾选的行", async () => {
    const { fetchAllFilteredDevices, batchDeleteDevices } = await import(
      "@/features/devices/api/devices.api"
    );
    mockDevices = [createMockDevice(1), createMockDevice(2)];
    (fetchAllFilteredDevices as jest.Mock).mockResolvedValue({
      devices: [createMockDevice(1), createMockDevice(2)],
      total: 2,
    });
    (batchDeleteDevices as jest.Mock).mockResolvedValue({
      success: true,
      message: "已删除",
      deleted_count: 1,
      failed_count: 0,
    });

    render(<DeviceManagementView />);

    // 先选中第一行唤起浮动操作栏
    fireEvent.click(screen.getByRole("button", { name: "选择第一行" }));
    const bar = screen.getByRole("region", { name: "批量操作栏" });
    expect(bar).toBeInTheDocument();

    // 点击全选筛选结果
    fireEvent.click(screen.getByRole("button", { name: "全选筛选结果" }));
    expect(screen.getByText(/已全选筛选结果/)).toBeInTheDocument();

    // 取消选择第一行（device 1 进入 excludedIds）
    fireEvent.click(screen.getByRole("button", { name: "取消选择第一行" }));

    // 点击批量删除
    fireEvent.click(within(bar).getByRole("button", { name: "删除" }));

    await waitFor(() => {
      expect(fetchAllFilteredDevices).toHaveBeenCalled();
    });

    // 确认删除弹窗已打开并确认
    await waitFor(() => {
      expect(screen.getByRole("button", { name: "确认删除" })).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole("button", { name: "确认删除" }));

    await waitFor(() => {
      // 2 台设备排除 id=1 之后只剩 [2]
      expect(batchDeleteDevices).toHaveBeenCalledWith([2]);
    });
  });

  it("fetchAllFilteredDevices 失败时应展示错误 toast 且不打开删除弹窗", async () => {
    const toast = (await import("react-hot-toast")).default as unknown as {
      success: jest.Mock;
      error: jest.Mock;
    };
    const { fetchAllFilteredDevices, batchDeleteDevices } = await import(
      "@/features/devices/api/devices.api"
    );
    (fetchAllFilteredDevices as jest.Mock).mockRejectedValue(
      new Error("筛选结果超过 1000 台，请缩小筛选范围后再操作"),
    );

    render(<DeviceManagementView />);

    fireEvent.click(screen.getByRole("button", { name: "选择第一行" }));
    const bar = screen.getByRole("region", { name: "批量操作栏" });
    expect(bar).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "全选筛选结果" }));
    fireEvent.click(within(bar).getByRole("button", { name: "删除" }));

    await waitFor(() => {
      expect(fetchAllFilteredDevices).toHaveBeenCalled();
      expect(toast.error).toHaveBeenCalledWith("筛选结果超过 1000 台，请缩小筛选范围后再操作");
    });

    expect(screen.queryByRole("button", { name: "确认删除" })).not.toBeInTheDocument();
    expect(batchDeleteDevices).not.toHaveBeenCalled();
  });

  it("设备列表拓扑角色列应区分手动指定与自动识别", async () => {
    mockDevices = [
      createMockDevice(1, {
        name: "core-sw",
        topology_role: "core",
        topology_role_manual: true,
      }),
      createMockDevice(2, {
        name: "auto-sw",
        topology_role: "",
        topology_role_manual: false,
      }),
    ];

    render(<DeviceManagementView />);

    await waitFor(() => {
      expect(mockLoadDevices).toHaveBeenCalled();
    });

    expect(screen.getByText("核心")).toBeInTheDocument();
    expect(
      screen.getByTitle("未手动指定，由拓扑按类型/名称/链路自动识别"),
    ).toHaveTextContent("自动");
  });
});
