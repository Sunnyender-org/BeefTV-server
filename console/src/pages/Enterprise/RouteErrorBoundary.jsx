import React from 'react';
import {
  isChunkLoadError,
  recoverFromChunkLoadError,
} from '../../helpers/chunk-recovery';

export default class RouteErrorBoundary extends React.Component {
  constructor(props) {
    super(props);
    this.state = { hasError: false, error: null };
  }

  static getDerivedStateFromError(error) {
    return { hasError: true, error };
  }

  componentDidCatch(error) {
    console.error('Route render failed:', error);
    const recover = this.props.onRecover || recoverFromChunkLoadError;
    recover(error);
  }

  componentDidUpdate(prevProps) {
    if (this.state.hasError && prevProps.resetKey !== this.props.resetKey) {
      this.setState({ hasError: false, error: null });
    }
  }

  handleReload = () => {
    if (this.props.onReload) {
      this.props.onReload();
      return;
    }
    window.location.reload();
  };

  handleRetry = () => {
    this.setState({ hasError: false, error: null });
  };

  render() {
    if (!this.state.hasError) {
      return this.props.children;
    }
    const chunkError = isChunkLoadError(this.state.error);
    return (
      <main className='enterprise-notice' role='alert'>
        <h1>{chunkError ? '页面资源加载失败' : '页面暂时无法显示'}</h1>
        <p>
          {chunkError
            ? '网站刚刚更新或网络有波动，当前页面资源未能加载。点击重新加载即可恢复。'
            : '当前页面遇到意外问题，你可以重新加载页面，或先切换到其他页面继续使用。'}
        </p>
        <div className='enterprise-notice-actions'>
          <button
            type='button'
            className='global-button'
            onClick={this.handleReload}
          >
            重新加载
          </button>
          {!chunkError && (
            <button
              type='button'
              className='global-button secondary'
              onClick={this.handleRetry}
            >
              重试
            </button>
          )}
        </div>
      </main>
    );
  }
}
