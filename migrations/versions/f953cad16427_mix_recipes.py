"""Shared playlist mixer recipes."""
from alembic import op
import sqlalchemy as sa

revision='f953cad16427'
down_revision='e842bfc05316'
branch_labels=None
depends_on=None


def upgrade():
    op.create_table('mix_recipes',sa.Column('id',sa.String(36),primary_key=True),
        sa.Column('owner_id',sa.String(100),nullable=False),sa.Column('name',sa.String(200),nullable=False),
        sa.Column('config',sa.JSON(),nullable=False),sa.Column('version',sa.Integer(),nullable=False))
    op.create_index('ix_mix_recipes_owner_id','mix_recipes',['owner_id'])
    op.add_column('playback_sessions',sa.Column('auto_dj',sa.JSON(),nullable=True))


def downgrade():
    op.drop_column('playback_sessions','auto_dj')
    op.drop_table('mix_recipes')
