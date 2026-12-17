import React from 'react'
import ReactDOM from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import { ConfigProvider } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import dayjs from 'dayjs'
import 'dayjs/locale/zh-cn'
import App from './App.jsx'
import './styles.css'

dayjs.locale('zh-cn')

const theme = {
  token: {
    colorPrimary: '#1f8a5b',
    colorInfo: '#1f8a5b',
    colorSuccess: '#1f8a5b',
    colorLink: '#1f8a5b',
    borderRadius: 10,
    colorBgLayout: '#f4f6f9',
    fontFamily:
      '-apple-system, BlinkMacSystemFont, "Segoe UI", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", sans-serif',
  },
  components: {
    Menu: {
      itemBg: 'transparent',
      itemSelectedBg: '#e6f2ec',
      itemSelectedColor: '#1f8a5b',
      itemHoverBg: '#f0f4f2',
      itemHeight: 38,
      iconSize: 16,
      itemMarginInline: 8,
      subMenuItemBg: 'transparent',
    },
    Table: {
      headerBg: '#f7f9fb',
      headerColor: '#6b7785',
      rowHoverBg: '#f6faf8',
    },
    Card: {
      paddingLG: 20,
    },
    Button: {
      primaryShadow: 'none',
    },
  },
}

ReactDOM.createRoot(document.getElementById('root')).render(
  <React.StrictMode>
    <ConfigProvider locale={zhCN} theme={theme}>
      <BrowserRouter>
        <App />
      </BrowserRouter>
    </ConfigProvider>
  </React.StrictMode>,
)
