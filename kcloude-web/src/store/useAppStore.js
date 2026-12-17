import { create } from 'zustand'
import { clearAuth, getToken, getUser } from '../api/client'

export const useAppStore = create((set) => ({
  collapsed: false,
  toggleCollapsed: () => set((s) => ({ collapsed: !s.collapsed })),
  sidebarOpen: false,
  setSidebarOpen: (open) => set({ sidebarOpen: open }),
  clusterId: 'prod-sh',
  setClusterId: (clusterId) => set({ clusterId }),
  autoRefresh: true,
  toggleAutoRefresh: () => set((s) => ({ autoRefresh: !s.autoRefresh })),
  token: getToken(),
  user: getUser(),
  setAuth: (token, user) => set({ token, user }),
  logout: () => {
    clearAuth()
    set({ token: '', user: null })
  },
}))
