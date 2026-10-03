import React from 'react';
import {createRoot} from 'react-dom/client';
import Connections from './Connections';
import './style.css';
createRoot(document.getElementById('connect-root')!).render(<React.StrictMode><Connections initial/></React.StrictMode>);
