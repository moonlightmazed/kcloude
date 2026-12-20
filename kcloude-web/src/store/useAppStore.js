import { create } from 'zustand'
import { clearAuth, getCluster, getToken, getUser, setCluster } from '../api/client'

export const useAppStore = create((set) => ({
  collapsed: false,
  toggleCollapsed: () => set((s) => ({ collapsed: !s.collapsed })),
  sidebarOpen: false,
  setSidebarOpen: (open) => set({ sidebarOpen: open }),
  clusterId: getCluster(),
  setClusterId: (clusterId) => {
    setCluster(clusterId)
    set({ clusterId })
  },
  autoRefresh: true,
  defaultCluster: '',
  setDefaultCluster: (defaultCluster) => set({ defaultCluster }),
  toggleAutoRefresh: () => set((s) => ({ autoRefresh: !s.autoRefresh })),
  token: getToken(),
  user: getUser(),
  setAuth: (token, user) => set({ token, user }),
  logout: () => {
    clearAuth()
    set({ token: '', user: null })
  },
}))
