"""Owned reusable rule documents. Applying a preset copies its rule, not a live reference."""
import hashlib
import json
from uuid import UUID

from fastapi import Depends, HTTPException, Query
from pydantic import BaseModel, ConfigDict, Field, field_validator, model_validator
from sqlalchemy import delete, func, select, update
from sqlalchemy.exc import IntegrityError

from .models import FilterPreset, FilterPresetReceipt
from .rules import Rule, validate_tree


class Mutation(BaseModel):
    model_config = ConfigDict(extra='forbid')
    operation_id: UUID
    user_id: str = Field(min_length=1, max_length=100)
    expected_version: int = Field(ge=0)


class SavePreset(Mutation):
    name: str = Field(min_length=1, max_length=200)
    rule: Rule

    @field_validator('name')
    @classmethod
    def name_not_blank(cls, value):
        if not value.strip(): raise ValueError('필터 이름을 입력하세요.')
        return value.strip()

    @model_validator(mode='after')
    def bounded_rule(self):
        validate_tree(self.rule)
        return self


class DeletePreset(Mutation):
    expected_version: int = Field(ge=1)


def document(row, include_rule=True):
    result = dict(id=row.id, name=row.name, version=row.version)
    if include_rule: result['rule'] = row.rule
    return result


def install_filter_preset_routes(app, auth, session):
    def owned(db, actor, ident):
        row = db.get(FilterPreset, str(ident))
        if row is None or row.owner_id != actor.user_id:
            raise HTTPException(404, '저장 필터를 찾을 수 없습니다.')
        return row

    @app.get('/api/filter-presets')
    def listing(q: str = Query('', max_length=200), offset: int = Query(0, ge=0, le=100000),
                limit: int = Query(50, ge=1, le=100), actor=Depends(auth), db=Depends(session)):
        clauses = [FilterPreset.owner_id == actor.user_id]
        if q.strip():
            escaped = q.strip().replace('\\', '\\\\').replace('%', '\\%').replace('_', '\\_')
            clauses.append(FilterPreset.name.ilike('%' + escaped + '%', escape='\\'))
        count = db.scalar(select(func.count()).select_from(FilterPreset).where(*clauses))
        rows = db.execute(select(FilterPreset.id, FilterPreset.name, FilterPreset.version).where(*clauses)
                          .order_by(FilterPreset.name, FilterPreset.id).offset(offset).limit(limit))
        return dict(items=[dict(id=r.id, name=r.name, version=r.version) for r in rows], total=count, offset=offset)

    @app.get('/api/filter-presets/{preset_id}')
    def get(preset_id: UUID, actor=Depends(auth), db=Depends(session)):
        return document(owned(db, actor, preset_id))

    def mutate(ident, body, actor, db, removing=False):
        if body.user_id != actor.user_id:
            raise HTTPException(403, '편집한 계정과 현재 계정이 다릅니다.')
        ident = str(ident)
        digest = hashlib.sha256(json.dumps(dict(preset_id=ident, deleting=removing, **body.model_dump(mode='json')),
                                           sort_keys=True, separators=(',', ':')).encode()).hexdigest()

        def receipt():
            old = db.get(FilterPresetReceipt, (actor.user_id, str(body.operation_id)))
            if old and old.request_hash != digest:
                raise HTTPException(409, '같은 필터 변경 ID의 내용이 다릅니다.')
            return old

        if old := receipt(): return old.result
        row = db.get(FilterPreset, ident)
        if row is not None and row.owner_id != actor.user_id:
            raise HTTPException(404, '저장 필터를 찾을 수 없습니다.')

        def conflict():
            db.rollback()
            if old := receipt(): return old.result
            raise HTTPException(409, '필터가 변경되거나 삭제됐습니다. 새로 불러와 비교하거나 새 필터로 저장하세요.')

        if removing:
            changed = db.execute(delete(FilterPreset).where(FilterPreset.id == ident, FilterPreset.owner_id == actor.user_id,
                                                           FilterPreset.version == body.expected_version))
            if changed.rowcount != 1: return conflict()
            result = dict(id=ident, deleted=True, version=body.expected_version)
        elif body.expected_version == 0:
            if row is not None: return conflict()
            db.add(FilterPreset(id=ident, owner_id=actor.user_id, name=body.name, rule=body.rule.model_dump(mode='json')))
        else:
            changed = db.execute(update(FilterPreset).where(FilterPreset.id == ident, FilterPreset.owner_id == actor.user_id,
                                FilterPreset.version == body.expected_version).values(name=body.name,
                                rule=body.rule.model_dump(mode='json'), version=body.expected_version + 1))
            if changed.rowcount != 1: return conflict()
        try:
            db.flush()
            if not removing:
                db.expire_all()
                result = document(db.get(FilterPreset, ident))
            db.add(FilterPresetReceipt(user_id=actor.user_id, operation_id=str(body.operation_id), request_hash=digest, result=result))
            db.commit()
            return result
        except IntegrityError:
            return conflict()

    @app.put('/api/filter-presets/{preset_id}')
    def save(preset_id: UUID, body: SavePreset, actor=Depends(auth), db=Depends(session)):
        return mutate(preset_id, body, actor, db)

    @app.delete('/api/filter-presets/{preset_id}')
    def remove(preset_id: UUID, body: DeletePreset, actor=Depends(auth), db=Depends(session)):
        return mutate(preset_id, body, actor, db, True)
