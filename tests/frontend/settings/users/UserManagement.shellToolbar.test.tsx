import React from 'react'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

import { UserManagement } from '@/features/settings/components/users/UserManagement'
import { SettingsShellProvider } from '@/features/settings/context/SettingsShellContext'
import { useSettingsShellState } from '@/features/settings/hooks/useSettingsShellState'
import { SettingsToolbar } from '@/features/settings/shell/SettingsToolbar'
import { SettingsStatsStrip } from '@/features/settings/shell/SettingsStatsStrip'

const mockUseUserManagement = jest.fn()
const mockUsePermission = jest.fn()

const updateQueryParamsMock = jest.fn()

jest.mock('@/features/settings/hooks/useUserManagement', () => ({
  useUserManagement: () => mockUseUserManagement(),
}))

jest.mock('@/lib/contexts/auth-context', () => ({
  usePermission: (permission: unknown) => mockUsePermission(permission),
}))

jest.mock('react-hot-toast', () => ({
  toast: {
    success: jest.fn(),
    error: jest.fn(),
  },
}))

jest.mock('@/features/settings/components/users/UserFormDialog', () => ({
  UserFormDialog: (props: { open: boolean; mode: string }) => (
    <div data-testid={`user-form-dialog-${props.mode}`}>open:{String(props.open)}</div>
  ),
}))

jest.mock('@/features/settings/components/users/UserPasswordDialog', () => ({
  UserPasswordDialog: (props: { open: boolean }) => (
    <div data-testid="user-password-dialog">open:{String(props.open)}</div>
  ),
}))

jest.mock('@/features/settings/components/users/UserPermissionsDialog', () => ({
  UserPermissionsDialog: (props: { open: boolean }) => (
    <div data-testid="user-permissions-dialog">open:{String(props.open)}</div>
  ),
}))

describe('UserManagement 列表页壳层工具栏与统计迁移', () => {
  beforeEach(() => {
    mockUsePermission.mockReturnValue(true)
    mockUseUserManagement.mockReturnValue({
      users: [],
      totalCount: 0,
      page: 1,
      pageSize: 10,
      stats: {
        totalUsers: 10,
        activeUsers: 8,
        inactiveUsers: 1,
        lockedUsers: 1,
      },
      roles: [],
      isLoading: false,
      isRolesLoading: false,
      isDeleting: false,
      isCreating: false,
      isUpdating: false,
      isChangingPassword: false,
      updateQueryParams: updateQueryParamsMock,
      deleteUser: jest.fn(),
      createUser: jest.fn(),
      updateUser: jest.fn(),
      changePassword: jest.fn(),
      activateUser: jest.fn(),
      deactivateUser: jest.fn(),
      lockUser: jest.fn(),
      unlockUser: jest.fn(),
      error: null,
      rolesError: null,
    })
  })

  afterEach(() => {
    jest.clearAllMocks()
  })

  it('不再渲染统计小卡片，搜索/新增能力继续由壳层工具栏渲染', async () => {
    const user = userEvent.setup()

    const ShellUi: React.FC = () => {
      const { activeTabCapabilities } = useSettingsShellState()
      return (
        <div data-testid="shell-ui">
          <SettingsStatsStrip stats={activeTabCapabilities?.stats ?? []} />
          <SettingsToolbar
            toolbar={activeTabCapabilities?.toolbar}
            primaryActions={activeTabCapabilities?.primaryActions}
            secondaryActions={activeTabCapabilities?.secondaryActions}
          />
        </div>
      )
    }

    render(
      <SettingsShellProvider activeTabKey="users">
        <div data-testid="page-ui">
          <UserManagement />
        </div>
        <ShellUi />
      </SettingsShellProvider>
    )

    const pageUi = within(screen.getByTestId('page-ui'))
    const shellUi = within(screen.getByTestId('shell-ui'))

    await waitFor(() => {
      expect(shellUi.getByRole('textbox', { name: '搜索用户' })).toBeInTheDocument()
      expect(shellUi.getByRole('button', { name: '添加用户' })).toBeInTheDocument()
    })

    for (const label of ['总用户数', '活跃用户', '停用用户', '锁定用户']) {
      expect(pageUi.queryByText(label)).not.toBeInTheDocument()
      expect(shellUi.queryByText(label)).not.toBeInTheDocument()
    }

    await user.type(shellUi.getByRole('textbox', { name: '搜索用户' }), 'alice{enter}')
    await waitFor(() => {
      expect(updateQueryParamsMock).toHaveBeenCalledWith({ keyword: 'alice', page: 1 })
    })

    expect(screen.getByTestId('user-form-dialog-create')).toHaveTextContent('open:false')
    await user.click(shellUi.getByRole('button', { name: '添加用户' }))
    expect(screen.getByTestId('user-form-dialog-create')).toHaveTextContent('open:true')
  })
})

