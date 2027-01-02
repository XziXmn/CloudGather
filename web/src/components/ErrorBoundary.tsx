import React from 'react'

interface State {
  hasError: boolean
  message: string
}

export class ErrorBoundary extends React.Component<{ children: React.ReactNode }, State> {
  state: State = { hasError: false, message: '' }

  static getDerivedStateFromError(error: Error): State {
    return {
      hasError: true,
      message: error?.message || '界面渲染时发生未知错误',
    }
  }

  componentDidCatch(error: Error, info: React.ErrorInfo) {
    console.error('Uncaught UI error:', error, info.componentStack)
  }

  render() {
    if (this.state.hasError) {
      return (
        <div className="grid min-h-dvh place-items-center bg-background px-4 text-foreground">
          <div className="soft-card w-full max-w-md space-y-3 p-6 text-center">
            <h1 className="text-[17px] font-semibold">页面遇到异常</h1>
            <p className="text-[13px] text-muted-foreground break-words">{this.state.message}</p>
            <div className="pt-1">
              <button
                type="button"
                onClick={() => window.location.reload()}
                className="pressable rounded-lg bg-primary px-4 py-2 text-[13px] font-medium text-primary-foreground hover:opacity-90"
              >
                刷新页面恢复
              </button>
            </div>
          </div>
        </div>
      )
    }
    return this.props.children
  }
}
