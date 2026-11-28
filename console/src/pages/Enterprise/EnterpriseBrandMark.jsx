import React from 'react';
import { Link } from 'react-router-dom';
import GlobalBrandMark from '../../components/common/logo/GlobalBrandMark';
import { isBeefTVSite, siteBrand } from '../../helpers/site-brand';

export function BrandHomeLink({ children, ...props }) {
  return isBeefTVSite() ? (
    <a {...props} href='/'>
      <img className='beeftv-brand-lockup' src='/assets/beeftv-logo.svg' alt='BeefTV' width='146' height='33' />
    </a>
  ) : (
    <Link {...props} to='/'>
      {children}
    </Link>
  );
}

export default function EnterpriseBrandMark(props) {
  return isBeefTVSite() ? (
    <img
      {...props}
      className={`beeftv-brand-mark ${props.className || ''}`}
      src={siteBrand().logo}
      alt={siteBrand().name}
      width='32'
      height='32'
    />
  ) : (
    <GlobalBrandMark {...props} />
  );
}
