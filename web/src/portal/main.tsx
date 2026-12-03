import { render } from 'preact';
import { App } from './App';
import '../shared/tokens.css';
import './portal.css';

render(<App />, document.getElementById('app')!);
