import React, { useEffect, useState } from 'react'
import axios from 'axios'
import { Alert, Button, Card, Form, Input } from 'antd'
import { BrowserRouter, Routes, Route, Navigate } from 'react-router-dom'
import { ConfigProvider } from 'antd'
import zhCN from 'antd/locale/zh_CN'
import MainLayout from './layouts/MainLayout'
import Dashboard from './pages/Dashboard'
import AuditLogs from './pages/AuditLogs'
import PII from './pages/PII'
import ContentSafety from './pages/ContentSafety'
import Alerts from './pages/Alerts'
import Usage from './pages/Usage'
import Configuration from './pages/Configuration'
import {
  AUTH_REQUIRED_EVENT,
  applyDashboardToken,
  getDashboardToken,
  setDashboardToken,
} from './auth'

const DashboardRoutes: React.FC = () => {
  return (
    <ConfigProvider locale={zhCN}>
      <BrowserRouter basename="/dashboard">
        <Routes>
          <Route path="/" element={<MainLayout />}>
            <Route index element={<Navigate to="/overview" replace />} />
            <Route path="overview" element={<Dashboard />} />
            <Route path="audit-logs" element={<AuditLogs />} />
            <Route path="pii" element={<PII />} />
            <Route path="content-safety" element={<ContentSafety />} />
            <Route path="alerts" element={<Alerts />} />
            <Route path="usage" element={<Usage />} />
            <Route path="configuration" element={<Configuration />} />
          </Route>
        </Routes>
      </BrowserRouter>
    </ConfigProvider>
  )
}

const App: React.FC = () => {
  const [token, setToken] = useState(() => getDashboardToken())
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [form] = Form.useForm()

  useEffect(() => {
    applyDashboardToken(token)
  }, [token])

  useEffect(() => {
    const handleAuthRequired = () => {
      setToken('')
      setError('登录已失效，请重新输入网关 API Key')
    }
    window.addEventListener(AUTH_REQUIRED_EVENT, handleAuthRequired)
    return () => window.removeEventListener(AUTH_REQUIRED_EVENT, handleAuthRequired)
  }, [])

  const handleLogin = async (values: { token: string }) => {
    const candidate = values.token.trim()
    setLoading(true)
    setError('')
    try {
      await axios.get('/api/v1/status', {
        headers: { Authorization: `Bearer ${candidate}` },
      })
      setDashboardToken(candidate)
      setToken(candidate)
      form.resetFields()
    } catch (err: any) {
      const status = err?.response?.status
      setError(status === 401 ? '网关 API Key 无效' : '无法连接网关，请确认网关已启动')
    } finally {
      setLoading(false)
    }
  }

  if (!token) {
    return (
      <ConfigProvider locale={zhCN}>
        <div style={{
          minHeight: '100vh',
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'center',
          background: '#f5f5f5',
          padding: 24,
        }}>
          <Card title="AI Gateway Dashboard" style={{ width: 420 }}>
            {error && <Alert type="error" showIcon message={error} style={{ marginBottom: 16 }} />}
            <Form form={form} layout="vertical" onFinish={handleLogin}>
              <Form.Item
                name="token"
                label="网关 API Key"
                rules={[{ required: true, message: '请输入网关 API Key' }]}
              >
                <Input.Password autoFocus placeholder="请输入 Gateway API Key" />
              </Form.Item>
              <Button type="primary" htmlType="submit" loading={loading} block>
                进入 Dashboard
              </Button>
            </Form>
          </Card>
        </div>
      </ConfigProvider>
    )
  }

  return <DashboardRoutes />
}

export default App
