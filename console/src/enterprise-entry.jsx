import React from 'react';
import ReactDOM from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import '@douyinfe/semi-ui/dist/css/semi.css';
import 'react-toastify/dist/ReactToastify.css';
import './index.css';
import EnterpriseApp from './pages/Enterprise/EnterpriseApp';
import { i18nReady } from './i18n/i18n';
import { installChunkLoadRecovery } from './helpers/chunk-recovery';

installChunkLoadRecovery();

// Keep initialization failures visible without preventing the local-language UI.
i18nReady
  .catch((error) => console.error('Failed to initialize translations.', error))
  .then(() => {
    ReactDOM.createRoot(document.getElementById('root')).render(
      <BrowserRouter>
        <EnterpriseApp />
      </BrowserRouter>,
    );
  });
